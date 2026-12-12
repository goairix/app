package service

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// CleanupExpiredMultipartUploads rechecks candidates under a row lock shared with normal requests.
// The keyset cursor advances even on failure so one damaged upload cannot starve the next page.
func (svc *uploaderApplicationService) CleanupExpiredMultipartUploads(ctx context.Context) error {
	const pageSize = 100
	var after string
	var firstErr error
	var failures int
	for {
		now := time.Now()
		ids, err := svc.uploaderRepository.CleanupCandidates(ctx, now, after, pageSize)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		for _, id := range ids {
			if err := svc.cleanupMultipartUpload(ctx, id, now); err != nil {
				failures++
				if firstErr == nil {
					firstErr = fmt.Errorf("upload %s: %w", id, err)
				}
				if ctx.Err() != nil {
					return errors.Join(firstErr, ctx.Err())
				}
			}
		}
		if len(ids) < pageSize {
			break
		}
		after = ids[len(ids)-1]
	}
	if failures > 0 {
		return fmt.Errorf("%d multipart uploads pending retry: %w", failures, firstErr)
	}
	return nil
}

func (svc *uploaderApplicationService) cleanupMultipartUpload(ctx context.Context, id string, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return svc.txManager.Transaction(ctx, func(tx context.Context) error {
		mu, err := svc.uploaderRepository.LockPendingMultipartUpload(tx, id, true)
		if err != nil || mu == nil {
			return err
		}
		if mu.ExpiresAt == nil {
			// Old releases did not record activity; grant a full lease on first observation.
			mu.Renew(time.Now())
			return svc.uploaderRepository.SaveMultipartUploadState(tx, mu)
		}
		if !mu.Expired(now) {
			return nil
		}
		if err := svc.storage.AbortMultipartUpload(tx, mu.Path, id); err != nil {
			return err
		}
		return svc.uploaderRepository.DeleteMultipartUpload(tx, id)
	})
}

// CleanupExpiredDirectUploads 清理超时未确认的客户端直传会话及其可能残留的云端孤儿对象。
func (svc *uploaderApplicationService) CleanupExpiredDirectUploads(ctx context.Context) error {
	if svc.directUploadRepository == nil {
		return nil
	}
	const pageSize = 100
	var (
		after    string
		firstErr error
		failures int
	)
	for {
		now := time.Now()
		ids, err := svc.directUploadRepository.CleanupDirectUploadCandidates(ctx, now, after, pageSize)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		for _, id := range ids {
			if cerr := svc.cleanupDirectUpload(ctx, id, now); cerr != nil {
				failures++
				if firstErr == nil {
					firstErr = fmt.Errorf("direct upload %s: %w", id, cerr)
				}
				if ctx.Err() != nil {
					return errors.Join(firstErr, ctx.Err())
				}
			}
		}
		if len(ids) < pageSize {
			break
		}
		after = ids[len(ids)-1]
	}
	if failures > 0 {
		return fmt.Errorf("%d direct uploads pending retry: %w", failures, firstErr)
	}
	return nil
}

func (svc *uploaderApplicationService) cleanupDirectUpload(ctx context.Context, ticketID string, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return svc.txManager.Transaction(ctx, func(tx context.Context) error {
		du, err := svc.directUploadRepository.LockPendingDirectUpload(tx, ticketID, true)
		if err != nil || du == nil {
			return err
		}
		if !du.Expired(now) {
			return nil
		}
		if svc.storage != nil && du.Path != "" {
			if derr := svc.storage.Delete(tx, du.Path); derr != nil {
				return derr
			}
		}
		return svc.directUploadRepository.DeleteDirectUpload(tx, ticketID)
	})
}
