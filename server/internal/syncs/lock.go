package syncs

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
)

// ExecutionLockKey is Sync#syncable_execution_lock_key:
// MD5("sync:<type>:<id>") as a number, modulo 2**62.
func ExecutionLockKey(syncableType, syncableID string) int64 {
	return hashKey(md5Hex("sync:"+syncableType+":"+syncableID), 62)
}

// autoMatchLockKey is Family#lock_auto_match_transfers!'s key:
// SHA1("auto_match_transfers:<family id>") as a number, modulo 2**63.
func autoMatchLockKey(familyID string) int64 {
	sum := sha1.Sum([]byte("auto_match_transfers:" + familyID))
	return hashKey(hex.EncodeToString(sum[:]), 63)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hashKey(hexDigest string, bits uint) int64 {
	n, _ := new(big.Int).SetString(hexDigest, 16)
	modulus := new(big.Int).Lsh(big.NewInt(1), bits)
	return n.Mod(n, modulus).Int64()
}

// withExecutionLock is Sync#with_syncable_execution_lock: the session-level
// advisory lock Rails takes, non-blocking. When it is held elsewhere, by a
// Rails worker or another Go one, the sync waits for a retry
// (ErrConcurrentSync).
func (l *lifecycle) withExecutionLock(ctx context.Context, sync *record, work func() error) error {
	key := ExecutionLockKey(sync.SyncableType, sync.SyncableID)
	var acquired bool
	if err := l.s.conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&acquired); err != nil {
		return fmt.Errorf("take the execution lock of %s %s: %w", sync.SyncableType, sync.SyncableID, err)
	}
	if !acquired {
		slog.Info("another sync of the syncable is running; deferring", "sync", sync.ID, "syncable", sync.SyncableType+"#"+sync.SyncableID)
		return ErrConcurrentSync
	}
	workErr := work()
	var released bool
	err := l.s.conn.QueryRow(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, key).Scan(&released)
	if err != nil {
		// The session may still hold the lock: close it rather than let the
		// pool hand it to another job, as Rails throws the connection away.
		closeErr := l.s.close(context.WithoutCancel(ctx))
		return errors.Join(workErr, fmt.Errorf("release the execution lock: %w", err), closeErr)
	}
	if !released {
		l.reportLostExecutionLock(ctx, sync)
	}
	return workErr
}
