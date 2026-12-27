package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

// projectRow is a projects table row. Converting to and from proto happens
// only here.
type projectRow struct {
	Name        string
	DisplayName string
	Description string
	CreateTime  int64
	UpdateTime  int64
	Etag        string
	Creator     string
}

func toProjectRow(p *pmv1.Project) projectRow {
	return projectRow{
		Name:        p.GetName(),
		DisplayName: p.GetDisplayName(),
		Description: p.GetDescription(),
		CreateTime:  p.GetCreateTime().AsTime().UnixNano(),
		UpdateTime:  p.GetUpdateTime().AsTime().UnixNano(),
		Etag:        p.GetEtag(),
		Creator:     p.GetCreator(),
	}
}

func (r projectRow) toProto() *pmv1.Project {
	return &pmv1.Project{
		Name:        r.Name,
		DisplayName: r.DisplayName,
		Description: r.Description,
		CreateTime:  timestamppb.New(time.Unix(0, r.CreateTime)),
		UpdateTime:  timestamppb.New(time.Unix(0, r.UpdateTime)),
		Etag:        r.Etag,
		Creator:     r.Creator,
	}
}

const projectColumns = "name, display_name, description, create_time, update_time, etag, creator"

func scanProject(scan func(...any) error) (*pmv1.Project, error) {
	var r projectRow
	if err := scan(&r.Name, &r.DisplayName, &r.Description, &r.CreateTime, &r.UpdateTime, &r.Etag, &r.Creator); err != nil {
		return nil, err
	}
	return r.toProto(), nil
}

type projects struct{ db *sqlitedb.DB }

func (p projects) Create(ctx context.Context, project *pmv1.Project) error {
	r := toProjectRow(project)
	res, err := p.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO projects (workspace, `+projectColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (name) DO NOTHING`,
		storage.ProjectWorkspace(r.Name), r.Name, r.DisplayName, r.Description,
		r.CreateTime, r.UpdateTime, r.Etag, r.Creator)
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrAlreadyExists)
}

func (p projects) Get(ctx context.Context, name string) (*pmv1.Project, error) {
	row := p.db.Q(ctx).QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE name = ?`, name)
	project, err := scanProject(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storage.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	return project, nil
}

// projectColumnsByField stores the fields of storage.ProjectSchema.
var projectColumnsByField = sqlitedb.Columns{
	"name":         "name",
	"display_name": "display_name",
	"creator":      "creator",
	"create_time":  "create_time",
	"update_time":  "update_time",
}

func (p projects) List(ctx context.Context, workspace string, q listing.Query) ([]*pmv1.Project, error) {
	rows, err := projectColumnsByField.Query(ctx, p.db.Q(ctx),
		`SELECT `+projectColumns+` FROM projects WHERE workspace = ?`, []any{workspace}, q)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	out := []*pmv1.Project{}
	for rows.Next() {
		project, err := scanProject(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		out = append(out, project)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	return out, nil
}

func (p projects) Update(ctx context.Context, project *pmv1.Project) error {
	r := toProjectRow(project)
	res, err := p.db.Q(ctx).ExecContext(ctx,
		`UPDATE projects SET display_name = ?, description = ?, update_time = ?, etag = ?
		 WHERE name = ?`,
		r.DisplayName, r.Description, r.UpdateTime, r.Etag, r.Name)
	if err != nil {
		return fmt.Errorf("update project: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (p projects) Delete(ctx context.Context, name string) error {
	res, err := p.db.Q(ctx).ExecContext(ctx, `DELETE FROM projects WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}
