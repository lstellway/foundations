package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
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
	}, nil
}

const issueColumns = "name, project, title, description, status, priority, due_date, labels, rank, create_time, update_time, etag"

func scanIssue(scan func(...any) error) (*pmv1.Issue, error) {
	var r issueRow
	err := scan(&r.Name, &r.Project, &r.Title, &r.Description, &r.Status, &r.Priority,
		&r.DueDate, &r.Labels, &r.Rank, &r.CreateTime, &r.UpdateTime, &r.Etag)
	if err != nil {
		return nil, err
	}
	return r.toProto()
}

type issues struct{ q querier }

func (i issues) NextNumber(ctx context.Context, project string) (int64, error) {
	var n int64
	err := i.q.QueryRowContext(ctx,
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
	_, err = i.q.ExecContext(ctx,
		`INSERT INTO issues (`+issueColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Project, r.Title, r.Description, r.Status, r.Priority,
		r.DueDate, r.Labels, r.Rank, r.CreateTime, r.UpdateTime, r.Etag)
	if err != nil {
		return constraintError(err, "create issue")
	}
	return nil
}

func (i issues) Get(ctx context.Context, name string) (*pmv1.Issue, error) {
	row := i.q.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE name = ?`, name)
	issue, err := scanIssue(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storage.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get issue: %w", err)
	}
	return issue, nil
}

func (i issues) List(ctx context.Context, q storage.IssueQuery) ([]*pmv1.Issue, error) {
	where := []string{"project = ?"}
	args := []any{q.Project}
	if q.After != "" {
		if q.Reverse {
			where = append(where, "rank < ?")
		} else {
			where = append(where, "rank > ?")
		}
		args = append(args, q.After)
	}
	if len(q.Statuses) > 0 {
		where = append(where, "status IN (?"+strings.Repeat(", ?", len(q.Statuses)-1)+")")
		for _, s := range q.Statuses {
			args = append(args, int32(s))
		}
	}
	if q.Label != "" {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(labels) WHERE value = ?)")
		args = append(args, q.Label)
	}
	order := "rank"
	if q.Reverse {
		order = "rank DESC"
	}
	args = append(args, q.Limit)

	rows, err := i.q.QueryContext(ctx,
		`SELECT `+issueColumns+` FROM issues WHERE `+strings.Join(where, " AND ")+
			` ORDER BY `+order+` LIMIT ?`, args...)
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
	res, err := i.q.ExecContext(ctx,
		`UPDATE issues SET title = ?, description = ?, status = ?, priority = ?, due_date = ?,
		 labels = ?, rank = ?, update_time = ?, etag = ?
		 WHERE name = ?`,
		r.Title, r.Description, r.Status, r.Priority, r.DueDate,
		r.Labels, r.Rank, r.UpdateTime, r.Etag, r.Name)
	if err != nil {
		return constraintError(err, "update issue")
	}
	return expectOneRow(res, storage.ErrNotFound)
}

func (i issues) Delete(ctx context.Context, name string) error {
	res, err := i.q.ExecContext(ctx, `DELETE FROM issues WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete issue: %w", err)
	}
	return expectOneRow(res, storage.ErrNotFound)
}
