package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

// issueRow is an issues table row. Converting to and from proto happens only
// here.
type issueRow struct {
	Name        string
	Project     string
	Title       string
	Description string
	Status      int32
	Priority    int32
	DueDate     string
	Labels      string
	Rank        string
	CreateTime  int64
	UpdateTime  int64
	Etag        string
	Creator     string
}

func toIssueRow(i *pmv1.Issue) (issueRow, error) {
	labels, err := json.Marshal(i.GetLabels())
	if err != nil {
		return issueRow{}, err
	}
	if i.GetLabels() == nil {
		labels = []byte("[]")
	}
	return issueRow{
		Name:        i.GetName(),
		Project:     storage.IssueProject(i.GetName()),
		Title:       i.GetTitle(),
		Description: i.GetDescription(),
		Status:      int32(i.GetStatus()),
		Priority:    int32(i.GetPriority()),
		DueDate:     i.GetDueDate(),
		Labels:      string(labels),
		Rank:        i.GetRank(),
		CreateTime:  i.GetCreateTime().AsTime().UnixNano(),
		UpdateTime:  i.GetUpdateTime().AsTime().UnixNano(),
		Etag:        i.GetEtag(),
		Creator:     i.GetCreator(),
	}, nil
}

func (r issueRow) toProto() (*pmv1.Issue, error) {
	var labels []string
	if err := json.Unmarshal([]byte(r.Labels), &labels); err != nil {
		return nil, fmt.Errorf("issue %s: labels: %w", r.Name, err)
	}
	if len(labels) == 0 {
		labels = nil
	}
	return &pmv1.Issue{
		Name:        r.Name,
		Title:       r.Title,
		Description: r.Description,
		Status:      pmv1.Issue_Status(r.Status),
		Priority:    pmv1.Issue_Priority(r.Priority),
		DueDate:     r.DueDate,
		Labels:      labels,
		Rank:        r.Rank,
		CreateTime:  timestamppb.New(time.Unix(0, r.CreateTime)),
		UpdateTime:  timestamppb.New(time.Unix(0, r.UpdateTime)),
		Etag:        r.Etag,
		Creator:     r.Creator,
	}, nil
}

const issueColumns = "name, project, title, description, status, priority, due_date, labels, rank, create_time, update_time, etag, creator"

func scanIssue(scan func(...any) error) (*pmv1.Issue, error) {
	var r issueRow
	err := scan(&r.Name, &r.Project, &r.Title, &r.Description, &r.Status, &r.Priority,
		&r.DueDate, &r.Labels, &r.Rank, &r.CreateTime, &r.UpdateTime, &r.Etag, &r.Creator)
	if err != nil {
		return nil, err
	}
	return r.toProto()
}

type issues struct{ db *sqlitedb.DB }

func (i issues) NextNumber(ctx context.Context, project string) (int64, error) {
	var n int64
	err := i.db.Q(ctx).QueryRowContext(ctx,
		`UPDATE projects SET last_issue_number = last_issue_number + 1 WHERE name = ?
		 RETURNING last_issue_number`, project).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("next issue number: %w", err)
	}
	return n, nil
}

func (i issues) Create(ctx context.Context, issue *pmv1.Issue) error {
	r, err := toIssueRow(issue)
	if err != nil {
		return fmt.Errorf("create issue: %w", err)
	}
	_, err = i.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO issues (`+issueColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Project, r.Title, r.Description, r.Status, r.Priority,
		r.DueDate, r.Labels, r.Rank, r.CreateTime, r.UpdateTime, r.Etag, r.Creator)
	if err != nil {
		return writeError(err, "create issue")
	}
	return nil
}

func (i issues) Get(ctx context.Context, name string) (*pmv1.Issue, error) {
	row := i.db.Q(ctx).QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE name = ?`, name)
	issue, err := scanIssue(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storage.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get issue: %w", err)
	}
	return issue, nil
}

// issueColumnsByField stores the fields of storage.IssueSchema.
var issueColumnsByField = sqlitedb.Columns{
	"name":        "name",
	"title":       "title",
	"status":      "status",
	"priority":    "priority",
	"due_date":    "due_date",
	"labels":      "labels",
	"rank":        "rank",
	"creator":     "creator",
	"create_time": "create_time",
	"update_time": "update_time",
}

func (i issues) List(ctx context.Context, project string, q listing.Query) ([]*pmv1.Issue, error) {
	rows, err := issueColumnsByField.Query(ctx, i.db.Q(ctx),
		`SELECT `+issueColumns+` FROM issues WHERE project = ?`, []any{project}, q)
	if err != nil {
		return nil, fmt.Errorf("list issues: %w", err)
	}
	defer rows.Close()

	out := []*pmv1.Issue{}
	for rows.Next() {
		issue, err := scanIssue(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("list issues: %w", err)
		}
		out = append(out, issue)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list issues: %w", err)
	}
	return out, nil
}

func (i issues) Update(ctx context.Context, issue *pmv1.Issue) error {
	r, err := toIssueRow(issue)
	if err != nil {
		return fmt.Errorf("update issue: %w", err)
	}
	res, err := i.db.Q(ctx).ExecContext(ctx,
		`UPDATE issues SET title = ?, description = ?, status = ?, priority = ?, due_date = ?,
		 labels = ?, rank = ?, update_time = ?, etag = ?
		 WHERE name = ?`,
		r.Title, r.Description, r.Status, r.Priority, r.DueDate,
		r.Labels, r.Rank, r.UpdateTime, r.Etag, r.Name)
	if err != nil {
		return writeError(err, "update issue")
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (i issues) Delete(ctx context.Context, name string) error {
	res, err := i.db.Q(ctx).ExecContext(ctx, `DELETE FROM issues WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete issue: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}
