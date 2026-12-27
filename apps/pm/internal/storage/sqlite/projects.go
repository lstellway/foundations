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
}

func toProjectRow(p *pmv1.Project) projectRow {
	return projectRow{
		Name:        p.GetName(),
		DisplayName: p.GetDisplayName(),
		Description: p.GetDescription(),
		CreateTime:  p.GetCreateTime().AsTime().UnixNano(),
		UpdateTime:  p.GetUpdateTime().AsTime().UnixNano(),
		Etag:        p.GetEtag(),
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
	}
}

const projectColumns = "name, display_name, description, create_time, update_time, etag"

func scanProject(scan func(...any) error) (*pmv1.Project, error) {
	var r projectRow
	if err := scan(&r.Name, &r.DisplayName, &r.Description, &r.CreateTime, &r.UpdateTime, &r.Etag); err != nil {
		return nil, err
	}
	return r.toProto(), nil
}

type projects struct{ q querier }

func (p projects) Create(ctx context.Context, project *pmv1.Project) error {
	r := toProjectRow(project)
	res, err := p.q.ExecContext(ctx,
		`INSERT INTO projects (`+projectColumns+`) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (name) DO NOTHING`,
		r.Name, r.DisplayName, r.Description, r.CreateTime, r.UpdateTime, r.Etag)
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	return expectOneRow(res, storage.ErrAlreadyExists)
}

func (p projects) Get(ctx context.Context, name string) (*pmv1.Project, error) {
	row := p.q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE name = ?`, name)
	project, err := scanProject(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storage.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	return project, nil
}

func (p projects) List(ctx context.Context, after string, limit int) ([]*pmv1.Project, error) {
	rows, err := p.q.QueryContext(ctx,
		`SELECT `+projectColumns+` FROM projects WHERE name > ? ORDER BY name LIMIT ?`,
		after, limit)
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
	res, err := p.q.ExecContext(ctx,
		`UPDATE projects SET display_name = ?, description = ?, update_time = ?, etag = ?
		 WHERE name = ?`,
		r.DisplayName, r.Description, r.UpdateTime, r.Etag, r.Name)
	if err != nil {
		return fmt.Errorf("update project: %w", err)
	}
	return expectOneRow(res, storage.ErrNotFound)
}

func (p projects) Delete(ctx context.Context, name string) error {
	res, err := p.q.ExecContext(ctx, `DELETE FROM projects WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	return expectOneRow(res, storage.ErrNotFound)
}

// expectOneRow returns errNone if a statement changed no rows.
func expectOneRow(res sql.Result, errNone error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errNone
	}
	return nil
}
