package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	db "github.com/lehigh-university-libraries/scribe/internal/db"
)

// PinAutomaticContext records one classification and its selected context
// under the active job lease before any transcription work begins.
func (s *TranscriptionJobStore) PinAutomaticContext(ctx context.Context, fence TranscriptionAttemptFence, workspaceID, imageID, contextID uint64, evidence PageClassification) (Context, error) {
	var pinned Context
	attempt, err := transcriptionAttemptNumberToDB(fence)
	if err != nil {
		return pinned, err
	}
	err = s.withCheckpointLease(ctx, fence, 0, func(q *db.Queries, _ db.LockActiveTranscriptionJobLeaseManualRow) error {
		var err error
		pinned, _, err = lockContextSnapshotForWorkspace(ctx, q, contextID, workspaceID, imageID)
		if err != nil {
			return err
		}
		pinned.Classification = &evidence
		snapshot, err := json.Marshal(pinned)
		if err != nil {
			return err
		}
		result, err := q.PinTranscriptionJobContext(ctx, db.PinTranscriptionJobContextParams{
			ContextID: nullableUint64(pinned.ID), ContextSnapshot: snapshot, ID: fence.JobID,
			WorkspaceID: workspaceID, ItemImageID: imageID,
			AttemptNumber: attempt, InputRevision: fence.InputRevision, LeaseToken: nullableString(fence.LeaseToken),
		})
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return ErrTranscriptionJobFence
		}
		result, err = q.PinTranscriptionJobAttemptContext(ctx, db.PinTranscriptionJobAttemptContextParams{
			ContextSnapshot: snapshot, JobID: fence.JobID, AttemptNumber: fence.AttemptNumber,
			InputRevision: fence.InputRevision, LeaseToken: fence.LeaseToken,
		})
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return ErrTranscriptionJobFence
		}
		return nil
	})
	if err != nil {
		return Context{}, fmt.Errorf("pin automatic transcription context: %w", err)
	}
	return pinned, nil
}

// Checkpoint is private job state, scoped to the immutable input revision and
// context. It survives retries but never becomes a canonical page on its own.
func (s *TranscriptionJobStore) Checkpoint(ctx context.Context, fence TranscriptionAttemptFence) (string, error) {
	attempt, err := transcriptionAttemptNumberToDB(fence)
	if err != nil {
		return "", err
	}
	value, err := s.q.GetTranscriptionCheckpoint(ctx, db.GetTranscriptionCheckpointParams{
		ID: fence.JobID, AttemptNumber: attempt, InputRevision: fence.InputRevision,
		LeaseToken: nullableString(fence.LeaseToken),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrTranscriptionJobFence
	}
	return value.String, err
}

func (s *TranscriptionJobStore) withCheckpointLease(ctx context.Context, fence TranscriptionAttemptFence, deliveryWorkspaceID uint64, operation func(*db.Queries, db.LockActiveTranscriptionJobLeaseManualRow) error) error {
	attempt, err := transcriptionAttemptNumberToDB(fence)
	if err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	queries := s.q.WithTx(tx)
	if deliveryWorkspaceID != 0 {
		// Lock workspace before job. A shared lock excludes subscription changes
		// while allowing other progress writers and quota checks to proceed.
		if _, err := queries.LockWorkspaceForUseManual(ctx, deliveryWorkspaceID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrTranscriptionJobFence
			}
			return fmt.Errorf("lock task delivery workspace: %w", err)
		}
	}
	lease, err := queries.LockActiveTranscriptionJobLeaseManual(ctx, db.LockActiveTranscriptionJobLeaseManualParams{
		ID: fence.JobID, AttemptNumber: attempt, InputRevision: fence.InputRevision, LeaseToken: nullableString(fence.LeaseToken),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTranscriptionJobFence
		}
		return err
	}
	if deliveryWorkspaceID != 0 && lease.WorkspaceID != deliveryWorkspaceID {
		return ErrTranscriptionJobFence
	}
	if err := operation(queries, lease); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *TranscriptionJobStore) SaveCheckpoint(ctx context.Context, fence TranscriptionAttemptFence, lineID, payload string) error {
	return s.withCheckpointLease(ctx, fence, 0, func(q *db.Queries, _ db.LockActiveTranscriptionJobLeaseManualRow) error {
		return q.SaveTranscriptionCheckpoint(ctx, db.SaveTranscriptionCheckpointParams{JobID: fence.JobID, LineID: []byte(lineID), Payload: payload})
	})
}

func (s *TranscriptionJobStore) ClearCheckpoints(ctx context.Context, fence TranscriptionAttemptFence) error {
	return s.withCheckpointLease(ctx, fence, 0, func(q *db.Queries, _ db.LockActiveTranscriptionJobLeaseManualRow) error {
		return q.DeleteTranscriptionCheckpoints(ctx, fence.JobID)
	})
}

// LineCheckpoints reads results only for an active fenced attempt, never as
// part of job status or queue polling.
func (s *TranscriptionJobStore) LineCheckpoints(ctx context.Context, fence TranscriptionAttemptFence) (map[string]string, error) {
	var results map[string]string
	err := s.withCheckpointLease(ctx, fence, 0, func(q *db.Queries, _ db.LockActiveTranscriptionJobLeaseManualRow) error {
		rows, err := q.ListTranscriptionLineCheckpoints(ctx, fence.JobID)
		if err != nil {
			return err
		}
		results = make(map[string]string, len(rows))
		for _, row := range rows {
			results[string(row.LineID)] = row.Payload
		}
		return nil
	})
	return results, err
}

// SavePageProgress commits one bounded group of already recognized lines.
// Keep individual checkpoint rows for recovery and preserve event order.
// The shared workspace lock precedes the job lock, matching external request completion.
func (s *TranscriptionJobStore) SavePageProgress(ctx context.Context, fence TranscriptionAttemptFence, workspaceID uint64, results map[string]string, events []EventOutboxRecord, completed, failed int, last string) error {
	if workspaceID == 0 {
		return ErrTranscriptionJobFence
	}
	return s.withCheckpointLease(ctx, fence, workspaceID, func(q *db.Queries, lease db.LockActiveTranscriptionJobLeaseManualRow) error {
		for id, payload := range results {
			if id == "" {
				return errors.New("missing line checkpoint ID")
			}
			if err := q.SaveTranscriptionCheckpoint(ctx, db.SaveTranscriptionCheckpointParams{JobID: fence.JobID, LineID: []byte(id), Payload: payload}); err != nil {
				return err
			}
		}
		ids := make([]string, 0, len(events))
		for _, event := range events {
			imageID, ok := itemImageIDFromSubject(event.Subject)
			if !ok || imageID != lease.ItemImageID {
				return errors.New("task event does not match leased image")
			}
			if err := q.InsertEventOutbox(ctx, event.EventID, event.EventType, nullableUint64(lease.WorkspaceID), nullableString(event.Subject), event.BodyJSON); err != nil {
				return err
			}
			ids = append(ids, event.EventID)
		}
		if err := q.InsertTaskWebhookDeliveries(ctx, ids); err != nil {
			return err
		}
		return updateTranscriptionProgress(ctx, q, fence, completed, failed, "", "", last)
	})
}
