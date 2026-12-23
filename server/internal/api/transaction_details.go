package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

type transactionDetailsJSON struct {
	Transaction transactionJSON `json:"transaction"`
	Details     detailsJSON     `json:"details"`
}

type detailsJSON struct {
	Notes                string               `json:"notes"`
	OneTime              bool                 `json:"one_time"`
	Tags                 []transactionTagJSON            `json:"tags"`
	EditableFields       []string             `json:"editable_fields"`
	CanDelete            bool                 `json:"can_delete"`
	CanUnlock            bool                 `json:"can_unlock"`
	CanSplit             bool                 `json:"can_split"`
	Split                *splitJSON           `json:"split"`
	CanLinkTransfer      bool                 `json:"can_link_transfer"`
	TransferHint         bool                 `json:"transfer_hint"`
	Transfer             *transferDetailsJSON `json:"transfer"`
	Attachments          []attachmentJSON     `json:"attachments"`
	CanAttach            bool                 `json:"can_attach"`
	CanDeleteAttachments bool                 `json:"can_delete_attachments"`
	CanMerge             bool                 `json:"can_merge"`
	PossibleDuplicate    *transactionJSON     `json:"possible_duplicate"`
}

type transactionTagJSON struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type splitJSON struct {
	Original splitOriginalJSON `json:"original"`
	Parts    []splitPartJSON   `json:"parts"`
}

type splitOriginalJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Amount string `json:"amount"`
}

type splitPartJSON struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Amount   string        `json:"amount"`
	Category *categoryJSON `json:"category"`
}

type transferDetailsJSON struct {
	Suggested  bool             `json:"suggested"`
	Other      *transactionJSON `json:"other"`
	HasFees    bool             `json:"has_fees"`
	CanConfirm bool             `json:"can_confirm"`
	CanUnlink  bool             `json:"can_unlink"`
}

type attachmentJSON struct {
	ID          string  `json:"id"`
	Filename    string  `json:"filename"`
	ContentType *string `json:"content_type"`
	ByteSize    int64   `json:"byte_size"`
}

const tagUncategorizedColor = "#737373"

// getTransaction is TransactionsController#show.
func (s *Server) getTransaction(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	details, err := s.transactionDetails(r.Context(), currentFrom(r.Context()), entry)
	if errors.Is(err, errServedByRails) && s.rails != nil {
		s.rails.ServeHTTP(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, details)
}

// transactionDetails is TransactionJson#details_json.
func (s *Server) transactionDetails(ctx context.Context, current *Current, entry store.TransactionEntryRow) (transactionDetailsJSON, error) {
	loader, err := s.newTransactionLoader(ctx, current)
	if err != nil {
		return transactionDetailsJSON{}, err
	}
	transactionID := deref(entry.TransactionID)
	transaction, err := loader.one(ctx, transactionID)
	if err != nil {
		return transactionDetailsJSON{}, err
	}
	if transaction == nil {
		return transactionDetailsJSON{}, fmt.Errorf("transaction %s of entry %s not found", transactionID, entry.ID)
	}

	access := permission(entry.Permission)
	splitChild := entry.ParentEntryID != nil
	transfer, err := s.transactionTransfer(ctx, transactionID)
	if err != nil {
		return transactionDetailsJSON{}, err
	}
	details := detailsJSON{
		Notes:   deref(entry.Notes),
		OneTime: entry.Kind == "one_time",
		EditableFields: editableFields(editFacts{
			access:           access,
			categoryEditable: transaction.categoryEditable,
			transfer:         transaction.Transfer,
			splitChild:       splitChild,
			splitParent:      entry.SplitParent,
			linked:           presence(entry.ExternalID) != nil,
		}),
		CanDelete:            access.update() && !splitChild,
		CanUnlock:            access.update() && presence(entry.ExternalID) != nil && (entry.UserModified || entry.ImportLocked) && !entry.Excluded,
		CanLinkTransfer:      transferLinkable(entry, transfer != nil),
		CanAttach:            access.annotate(),
		CanDeleteAttachments: access.update(),
		CanMerge:             mergeable(entry),
	}
	steps := []func() error{
		func() (err error) { details.Tags, err = s.transactionTags(ctx, transactionID); return },
		func() (err error) { details.CanSplit, details.Split, err = s.splitDetails(ctx, current, entry); return },
		func() (err error) {
			details.TransferHint, err = s.transferHinted(ctx, current, entry, transfer != nil, *transaction)
			return
		},
		func() (err error) {
			details.Transfer, err = s.transferDetails(ctx, current, loader, entry, transfer)
			return
		},
		func() (err error) { details.Attachments, err = s.transactionAttachments(ctx, transactionID); return },
		func() (err error) { details.PossibleDuplicate, err = s.possibleDuplicate(ctx, loader, entry); return },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return transactionDetailsJSON{}, err
		}
	}
	return transactionDetailsJSON{Transaction: *transaction, Details: details}, nil
}

type editFacts struct {
	access           permission
	categoryEditable bool
	transfer         bool
	splitChild       bool
	splitParent      bool
	linked           bool
}

var userEditFields = []string{"name", "date", "amount", "notes", "excluded", "category_id", "merchant_id", "tag_ids", "one_time"}

// editableFields is Transaction::UserEdit#editable_fields.
func editableFields(f editFacts) []string {
	allowed := map[string]bool{}
	if f.access.annotate() {
		allowed["notes"] = true
		allowed["category_id"] = f.categoryEditable
		allowed["merchant_id"] = !f.transfer
		allowed["tag_ids"] = !f.transfer
	}
	if f.access.update() {
		fixedDate := f.linked || f.splitChild || f.splitParent
		allowed["name"] = !f.splitChild
		allowed["excluded"] = !f.splitParent
		allowed["one_time"] = !f.splitChild && !f.transfer
		allowed["date"] = !fixedDate
		allowed["amount"] = !fixedDate && !f.transfer
	}
	fields := []string{}
	for _, field := range userEditFields {
		if allowed[field] {
			fields = append(fields, field)
		}
	}
	return fields
}

// Transaction::TransferLink#linkable?
func transferLinkable(entry store.TransactionEntryRow, hasTransfer bool) bool {
	return !hasTransfer && entry.ParentEntryID == nil && !entry.SplitParent && permission(entry.Permission).update()
}

// TransactionJson#mergeable?
func mergeable(entry store.TransactionEntryRow) bool {
	return entry.Pending && entry.ParentEntryID == nil && permission(entry.Permission).update()
}

func (s *Server) transactionTransfer(ctx context.Context, transactionID string) (*store.TransactionTransferRow, error) {
	transfer, err := s.queries.TransactionTransfer(ctx, transactionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("transfer of %s: %w", transactionID, err)
	}
	return &transfer, nil
}

func (s *Server) transactionTags(ctx context.Context, transactionID string) ([]transactionTagJSON, error) {
	rows, err := s.queries.TransactionTags(ctx, &transactionID)
	if err != nil {
		return nil, fmt.Errorf("tags of %s: %w", transactionID, err)
	}
	tags := make([]transactionTagJSON, 0, len(rows))
	for _, row := range rows {
		color := row.Color
		if color == "" {
			color = tagUncategorizedColor
		}
		tags = append(tags, transactionTagJSON{ID: row.ID, Name: deref(row.Name), Color: color})
	}
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].Name < tags[j].Name })
	return tags, nil
}

// splitDetails answers can_split and split, from the original when the
// entry is one of its parts, as Transaction::Split does.
func (s *Server) splitDetails(ctx context.Context, current *Current, entry store.TransactionEntryRow) (bool, *splitJSON, error) {
	original := entry
	if entry.ParentEntryID != nil {
		parent, err := s.queries.TransactionEntry(ctx, store.TransactionEntryParams{EntryID: *entry.ParentEntryID, UserID: &current.User.ID})
		if err != nil {
			return false, nil, fmt.Errorf("split original %s: %w", *entry.ParentEntryID, err)
		}
		original = parent
	}
	exists := original.SplitParent
	possible := exists || !(slices.Contains(transferKinds, original.Kind) || original.Pending || original.Excluded)
	canSplit := permission(entry.Permission).update() && possible
	if !exists {
		return canSplit, nil, nil
	}
	rows, err := s.queries.SplitParts(ctx, &original.ID)
	if err != nil {
		return false, nil, fmt.Errorf("split parts of %s: %w", original.ID, err)
	}
	parts := make([]splitPartJSON, 0, len(rows))
	for _, row := range rows {
		var category *categoryJSON
		if row.CategoryID != nil {
			category = &categoryJSON{*row.CategoryID, deref(row.CategoryName), deref(row.CategoryColor), row.CategoryParentID, deref(row.CategoryIcon)}
		}
		parts = append(parts, splitPartJSON{ID: row.ID, Name: row.Name, Amount: row.Amount, Category: category})
	}
	return canSplit, &splitJSON{
		Original: splitOriginalJSON{ID: original.ID, Name: original.Name, Amount: original.Amount},
		Parts:    parts,
	}, nil
}

// Transaction::TransferLink#hinted?
func (s *Server) transferHinted(ctx context.Context, current *Current, entry store.TransactionEntryRow, hasTransfer bool, transaction transactionJSON) (bool, error) {
	if !transferLinkable(entry, hasTransfer) {
		return false, nil
	}
	hints, err := s.transferHints(ctx, current, []transactionJSON{transaction})
	return len(hints) > 0, err
}

// transferDetails is TransactionJson#transfer_json.
func (s *Server) transferDetails(ctx context.Context, current *Current, loader *transactionLoader, entry store.TransactionEntryRow, transfer *store.TransactionTransferRow) (*transferDetailsJSON, error) {
	if transfer == nil {
		return nil, nil
	}
	accountIDs := slices.Clone(transfer.FeeAccountIds)
	for _, id := range []*string{transfer.InflowAccountID, transfer.OutflowAccountID} {
		if id != nil {
			accountIDs = append(accountIDs, *id)
		}
	}
	permissions, err := s.accountPermissions(ctx, current.User.ID, accountIDs)
	if err != nil {
		return nil, err
	}
	writable := func(accountID *string) bool { return accountID != nil && permissions[*accountID].update() }

	otherTransactionID, otherAccountID := transfer.InflowTransactionID, transfer.InflowAccountID
	if transfer.InflowTransactionID == deref(entry.TransactionID) {
		otherTransactionID, otherAccountID = transfer.OutflowTransactionID, transfer.OutflowAccountID
	}
	var other *transactionJSON
	if otherAccountID != nil && permissions[*otherAccountID].shared() {
		if other, err = loader.one(ctx, otherTransactionID); err != nil {
			return nil, err
		}
	}
	feesWritable := true
	for _, id := range transfer.FeeAccountIds {
		feesWritable = feesWritable && permissions[id].update()
	}
	pending := transfer.Status == "pending"
	return &transferDetailsJSON{
		Suggested:  pending,
		Other:      other,
		HasFees:    transfer.HasFees,
		CanConfirm: pending && other != nil && permission(entry.Permission).update() && writable(otherAccountID),
		CanUnlink:  (writable(transfer.OutflowAccountID) || writable(transfer.InflowAccountID)) && feesWritable,
	}, nil
}

func (s *Server) transactionAttachments(ctx context.Context, transactionID string) ([]attachmentJSON, error) {
	rows, err := s.queries.TransactionAttachments(ctx, transactionID)
	if err != nil {
		return nil, fmt.Errorf("attachments of %s: %w", transactionID, err)
	}
	attachments := make([]attachmentJSON, 0, len(rows))
	for _, row := range rows {
		attachments = append(attachments, attachmentJSON{ID: row.ID, Filename: sanitizedFilename(row.Filename), ContentType: row.ContentType, ByteSize: row.ByteSize})
	}
	return attachments, nil
}

// possibleDuplicate is the details' possible_duplicate: the entry
// Transaction#potential_duplicate_entry names, wherever it is. One that is
// not a transaction fails in Rails, which is left to answer it.
func (s *Server) possibleDuplicate(ctx context.Context, loader *transactionLoader, entry store.TransactionEntryRow) (*transactionJSON, error) {
	if !mergeable(entry) || entry.PotentialDuplicateEntryID == "" {
		return nil, nil
	}
	id, ok := railsUUID(entry.PotentialDuplicateEntryID)
	if !ok {
		return nil, nil
	}
	duplicate, err := s.queries.EntryTransactionID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("possible duplicate %s: %w", id, err)
	}
	if deref(duplicate.EntryableType) != "Transaction" || duplicate.EntryableID == nil {
		return nil, errServedByRails
	}
	return loader.one(ctx, *duplicate.EntryableID)
}

// ActiveStorage::Filename#sanitized. Postgres text is valid UTF-8 already.
func sanitizedFilename(name string) string {
	trimmed := strings.Trim(name, "\x00\t\n\v\f\r ")
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("\u202E\x00%$|:;/<>?*\"\t\r\n\\", r) {
			return '-'
		}
		return r
	}, trimmed)
}
