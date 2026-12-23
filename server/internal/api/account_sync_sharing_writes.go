package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

const msgNotShareable = "An account can only be shared with other active members of the family."

// accountSharePermissions is AccountShare::PERMISSIONS.
var accountSharePermissions = []string{"full_control", "read_write", "read_only"}

// accessibleAccountForWrite is Current.user.accessible_accounts.find of a
// route's account id, pending deletion included. ok is false when the
// request was answered or handed to Rails.
func (s *Server) accessibleAccountForWrite(w http.ResponseWriter, r *http.Request, req *writeRequest) (store.GetAccessibleAccountForWriteRow, bool) {
	id, kind := pathRecordID(r, "account_id")
	if kind == idForRails {
		s.handToRails(w, r, req.body)
		return store.GetAccessibleAccountForWriteRow{}, false
	}
	if kind == idNoMatch {
		writeError(w, http.StatusNotFound, msgNotFound)
		return store.GetAccessibleAccountForWriteRow{}, false
	}
	row, err := s.queries.GetAccessibleAccountForWrite(r.Context(), store.GetAccessibleAccountForWriteParams{
		AccountID: id, FamilyID: req.current.Family.ID, UserID: req.current.User.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return row, false
	}
	if err != nil {
		internalError(w, r, fmt.Errorf("load account: %w", err))
		return row, false
	}
	return row, true
}

// syncAccount is SyncsController#create for an account: the account, or
// the bank connections it is linked through, sync unless already syncing.
func (s *Server) syncAccount(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.accessibleAccountForWrite(w, r, req)
	if !ok {
		return
	}
	targets, err := s.accountSyncables(ctx, row)
	if errors.Is(err, errLeaveToRails) || (err == nil && s.jobs == nil) {
		s.handToRails(w, r, req.body)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	for _, target := range targets {
		if err := s.syncUnlessSyncing(ctx, req.current, target); err != nil {
			internalError(w, r, err)
			return
		}
	}
	body, err := s.syncState(ctx, req.current, targets)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// accountSyncables: a linked account syncs with everything else on its
// connection. Links to anything but an Enable Banking account go to Rails.
func (s *Server) accountSyncables(ctx context.Context, row store.GetAccessibleAccountForWriteRow) ([]syncable, error) {
	links, err := s.queries.ListAccountBankConnections(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("list account links: %w", err)
	}
	if len(links) == 0 {
		return []syncable{{Type: "Account", ID: row.ID, FamilyID: row.FamilyID}}, nil
	}
	targets := make([]syncable, 0, len(links))
	for _, link := range links {
		if link.ProviderType != "EnableBankingAccount" || link.EnableBankingItemID == nil || link.FamilyID == nil {
			return nil, errLeaveToRails
		}
		targets = append(targets, syncable{Type: "EnableBankingItem", ID: *link.EnableBankingItemID, FamilyID: *link.FamilyID})
	}
	return targets, nil
}

func (s *Server) syncUnlessSyncing(ctx context.Context, current *Current, target syncable) error {
	syncing, err := s.isSyncing(ctx, target)
	if err != nil || syncing {
		return err
	}
	var syncID string
	err = s.inTx(ctx, func(q *store.Queries) error {
		var err error
		syncID, err = syncLater(ctx, q, target, time.Now())
		return err
	})
	if err != nil {
		return err
	}
	return s.enqueueSyncJobs(ctx, current, []string{syncID})
}

func (s *Server) isSyncing(ctx context.Context, target syncable) (bool, error) {
	syncing, err := s.queries.IsSyncing(ctx, store.IsSyncingParams{
		SyncableType: target.Type, SyncableID: target.ID,
		VisibleAfter: pgTimestamp(time.Now().Add(-syncVisibleFor)),
	})
	if err != nil {
		return false, fmt.Errorf("%s syncing: %w", target.Type, err)
	}
	return syncing, nil
}

// syncState is SyncsController#render_sync.
func (s *Server) syncState(ctx context.Context, current *Current, targets []syncable) (syncJSON, error) {
	state := syncJSON{}
	var latest pgtype.Timestamp
	for _, target := range targets {
		syncing, err := s.isSyncing(ctx, target)
		if err != nil {
			return state, err
		}
		state.Syncing = state.Syncing || syncing
		completedAt, err := s.queries.LatestCompletedSyncAt(ctx, store.LatestCompletedSyncAtParams{SyncableType: target.Type, SyncableID: target.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return state, fmt.Errorf("last synced at: %w", err)
		}
		if completedAt.Valid && (!latest.Valid || completedAt.Time.After(latest.Time)) {
			latest = completedAt
		}
	}
	state.LastSyncedAt = optionalRailsTime(latest, current.Location)
	return state, nil
}

// updateAccountSharing is AccountSharingsController#update: one member at a
// time, a null permission stops sharing with them.
func (s *Server) updateAccountSharing(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.accessibleAccountForWrite(w, r, req)
	if !ok {
		return
	}
	if deref(row.OwnerID) != req.current.User.ID {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	memberID, err := s.shareableMember(ctx, req, row)
	if errors.Is(err, errLeaveToRails) {
		s.handToRails(w, r, req.body)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if memberID == "" {
		writeError(w, http.StatusUnprocessableEntity, msgNotShareable)
		return
	}
	permission, valid := requestedPermission(req.params)
	if !valid {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(msgInvalidParam, "permission"))
		return
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		return setAccountShare(ctx, q, row.ID, memberID, permission, time.Now())
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.writeSharing(w, r, req.current, row.ID, row.OwnerID)
}

// shareableMember is members.find_by(id: params[:user_id].to_s); "" when
// there is no such member.
func (s *Server) shareableMember(ctx context.Context, req *writeRequest, row store.GetAccessibleAccountForWriteRow) (string, error) {
	id, isString := req.params["user_id"].(string)
	if !isString {
		return "", nil
	}
	switch classifyUUID(id) {
	case idForRails:
		return "", errLeaveToRails
	case idNoMatch:
		return "", nil
	}
	member, err := s.queries.GetShareableMember(ctx, store.GetShareableMemberParams{
		UserID: id, FamilyID: req.current.Family.ID, OwnerID: row.OwnerID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load member: %w", err)
	}
	return member, nil
}

// requestedPermission: the key must be there, with null or a permission.
func requestedPermission(params jsonParams) (*string, bool) {
	value, present := params["permission"]
	if !present {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	permission, isString := value.(string)
	if !isString || !slices.Contains(accountSharePermissions, permission) {
		return nil, false
	}
	return &permission, true
}

// setAccountShare is find_or_initialize_by(user:) then update! or destroy!.
func setAccountShare(ctx context.Context, q *store.Queries, accountID, userID string, permission *string, now time.Time) error {
	share, err := q.GetAccountShare(ctx, store.GetAccountShareParams{AccountID: accountID, UserID: userID})
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load share: %w", err)
	}
	switch {
	case permission == nil && exists:
		err = q.DeleteAccountShare(ctx, share.ID)
	case permission == nil:
		return nil
	case !exists:
		err = q.InsertAccountShare(ctx, store.InsertAccountShareParams{
			AccountID: accountID, UserID: userID, Permission: *permission, Now: pgTimestamp(now),
		})
	case share.Permission != *permission:
		err = q.UpdateAccountSharePermission(ctx, store.UpdateAccountSharePermissionParams{
			ID: share.ID, Permission: *permission, Now: pgTimestamp(now),
		})
	}
	if err != nil {
		return fmt.Errorf("save share: %w", err)
	}
	return nil
}
