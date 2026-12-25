// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const dataTaskColumns = `id, space_id, project_id, name, description, environment, image,
	secret_name, command, rollback_command, timeout_seconds, created_at, updated_at`

const dataTaskRunColumns = `id, space_id, project_id, task_id, task_name, kind, rollback_of,
	environment, target_id, namespace, image, secret_name, command, timeout_seconds,
	status, job_name, error_code, error_detail, log_text, requested_by, started_at, finished_at,
	created_at, updated_at`

func scanDataTask(row pgx.Row) (model.DataTask, error) {
	var t model.DataTask
	err := row.Scan(&t.ID, &t.SpaceID, &t.ProjectID, &t.Name, &t.Description, &t.Environment,
		&t.Image, &t.SecretName, &t.Command, &t.RollbackCommand, &t.TimeoutSeconds, &t.CreatedAt, &t.UpdatedAt)
	return t, mapErr(err)
}

func scanDataTaskRun(row pgx.Row) (model.DataTaskRun, error) {
	var r model.DataTaskRun
	err := row.Scan(&r.ID, &r.SpaceID, &r.ProjectID, &r.TaskID, &r.TaskName, &r.Kind, &r.RollbackOf,
		&r.Environment, &r.TargetID, &r.Namespace, &r.Image, &r.SecretName, &r.Command, &r.TimeoutSeconds,
		&r.Status, &r.JobName, &r.ErrorCode, &r.ErrorDetail, &r.LogText, &r.RequestedBy,
		&r.StartedAt, &r.FinishedAt, &r.CreatedAt, &r.UpdatedAt)
	return r, mapErr(err)
}

func (p *Postgres) ListDataTasks(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.DataTask, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+dataTaskColumns+` FROM project_data_task
		WHERE space_id = $1 AND project_id = $2
		ORDER BY created_at ASC, id ASC`, spaceID, projectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	tasks := []model.DataTask{}
	for rows.Next() {
		t, err := scanDataTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if len(tasks) == 0 {
		return tasks, nil
	}
	latest, err := p.latestDataTaskRuns(ctx, spaceID, projectID)
	if err != nil {
		return nil, err
	}
	for i := range tasks {
		if run, ok := latest[tasks[i].ID]; ok {
			runCopy := run
			tasks[i].LastRun = &runCopy
		}
	}
	return tasks, nil
}

func (p *Postgres) latestDataTaskRuns(ctx context.Context, spaceID, projectID uuid.UUID) (map[uuid.UUID]model.DataTaskRun, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT ON (task_id) `+dataTaskRunColumns+`
		FROM data_task_run
		WHERE space_id = $1 AND project_id = $2
		ORDER BY task_id, created_at DESC, id DESC`, spaceID, projectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]model.DataTaskRun{}
	for rows.Next() {
		run, err := scanDataTaskRun(rows)
		if err != nil {
			return nil, err
		}
		run.LogText = ""
		out[run.TaskID] = run
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func (p *Postgres) GetDataTask(ctx context.Context, spaceID, projectID, taskID uuid.UUID) (model.DataTask, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT `+dataTaskColumns+` FROM project_data_task
		WHERE id = $1 AND space_id = $2 AND project_id = $3`, taskID, spaceID, projectID)
	task, err := scanDataTask(row)
	if err != nil {
		return task, err
	}
	run, err := scanDataTaskRun(p.pool.QueryRow(ctx, `
		SELECT `+dataTaskRunColumns+` FROM data_task_run
		WHERE task_id = $1 AND space_id = $2 AND project_id = $3
		ORDER BY created_at DESC, id DESC LIMIT 1`, taskID, spaceID, projectID))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return task, err
	}
	if err == nil {
		run.LogText = ""
		task.LastRun = &run
	}
	return task, nil
}

func (p *Postgres) CreateDataTask(ctx context.Context, task model.DataTask) (model.DataTask, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO project_data_task
			(id, space_id, project_id, name, description, environment, image, secret_name, command, rollback_command, timeout_seconds)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING `+dataTaskColumns,
		task.ID, task.SpaceID, task.ProjectID, task.Name, task.Description, task.Environment,
		task.Image, task.SecretName, task.Command, task.RollbackCommand, task.TimeoutSeconds)
	return scanDataTask(row)
}

func (p *Postgres) UpdateDataTask(ctx context.Context, task model.DataTask) (model.DataTask, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_data_task SET
			name = $4, description = $5, environment = $6, image = $7, secret_name = $8,
			command = $9, rollback_command = $10, timeout_seconds = $11, updated_at = now()
		WHERE id = $1 AND space_id = $2 AND project_id = $3
		RETURNING `+dataTaskColumns,
		task.ID, task.SpaceID, task.ProjectID, task.Name, task.Description, task.Environment,
		task.Image, task.SecretName, task.Command, task.RollbackCommand, task.TimeoutSeconds)
	return scanDataTask(row)
}

func (p *Postgres) DeleteDataTask(ctx context.Context, spaceID, projectID, taskID uuid.UUID) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var found uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id FROM project_data_task
		WHERE id = $1 AND space_id = $2 AND project_id = $3 FOR UPDATE`,
		taskID, spaceID, projectID).Scan(&found); err != nil {
		return mapErr(err)
	}
	var active bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM data_task_run WHERE task_id = $1 AND status IN ('QUEUED','RUNNING'))`,
		taskID).Scan(&active); err != nil {
		return mapErr(err)
	}
	if active {
		return store.ErrDataTaskInProgress
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_data_task WHERE id = $1`, taskID); err != nil {
		return mapErr(err)
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ListDataTaskRuns(ctx context.Context, spaceID, projectID uuid.UUID, taskID *uuid.UUID, limit int) ([]model.DataTaskRun, error) {
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT ` + dataTaskRunColumns + ` FROM data_task_run WHERE space_id = $1 AND project_id = $2`
	args := []any{spaceID, projectID}
	if taskID != nil {
		q += ` AND task_id = $3`
		args = append(args, *taskID)
	}
	q += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d`, len(args)+1)
	args = append(args, limit)
	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	runs := []model.DataTaskRun{}
	for rows.Next() {
		run, err := scanDataTaskRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return runs, nil
}

func (p *Postgres) GetDataTaskRun(ctx context.Context, spaceID, projectID, taskID, runID uuid.UUID) (model.DataTaskRun, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT `+dataTaskRunColumns+` FROM data_task_run
		WHERE id = $1 AND task_id = $2 AND space_id = $3 AND project_id = $4`,
		runID, taskID, spaceID, projectID)
	return scanDataTaskRun(row)
}

func (p *Postgres) CreateDataTaskRun(ctx context.Context, run model.DataTaskRun) (model.DataTaskRun, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO data_task_run
			(id, space_id, project_id, task_id, task_name, kind, rollback_of, environment,
			 target_id, namespace, image, secret_name, command, timeout_seconds, status, job_name, requested_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		RETURNING `+dataTaskRunColumns,
		run.ID, run.SpaceID, run.ProjectID, run.TaskID, run.TaskName, run.Kind, run.RollbackOf,
		run.Environment, run.TargetID, run.Namespace, run.Image, run.SecretName, run.Command,
		run.TimeoutSeconds, run.Status, run.JobName, run.RequestedBy)
	var pgErr *pgconn.PgError
	if err := row.Scan(&run.ID, &run.SpaceID, &run.ProjectID, &run.TaskID, &run.TaskName, &run.Kind, &run.RollbackOf,
		&run.Environment, &run.TargetID, &run.Namespace, &run.Image, &run.SecretName, &run.Command, &run.TimeoutSeconds,
		&run.Status, &run.JobName, &run.ErrorCode, &run.ErrorDetail, &run.LogText, &run.RequestedBy,
		&run.StartedAt, &run.FinishedAt, &run.CreatedAt, &run.UpdatedAt); err != nil {
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "data_task_run_active_uniq" {
			return model.DataTaskRun{}, store.ErrDataTaskInProgress
		}
		return model.DataTaskRun{}, mapErr(err)
	}
	return run, nil
}

func (p *Postgres) UpdateDataTaskRun(ctx context.Context, runID uuid.UUID, status, errorCode, errorDetail, logText string, started, finished bool) (model.DataTaskRun, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE data_task_run SET
			status = $2, error_code = $3, error_detail = $4, log_text = $5,
			started_at = CASE WHEN $6 THEN COALESCE(started_at, now()) ELSE started_at END,
			finished_at = CASE WHEN $7 THEN now() ELSE finished_at END,
			updated_at = now()
		WHERE id = $1
		RETURNING `+dataTaskRunColumns,
		runID, status, errorCode, errorDetail, logText, started, finished)
	return scanDataTaskRun(row)
}
