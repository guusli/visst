-- Writes to categories, tags and merchants (catalog writes).

-- name: SessionExists :one
SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $1)::boolean;

-- name: GetFamilyCategory :one
SELECT id, name, color, lucide_icon, parent_id, family_id
FROM categories
WHERE family_id = @family_id AND id = @id;

-- Category#subcategory? of the category with this id: a parent that exists.
-- name: CategoryIsSubcategory :one
SELECT EXISTS (
  SELECT 1 FROM categories c JOIN categories p ON p.id = c.parent_id WHERE c.id = $1
)::boolean;

-- name: CategoryHasSubcategories :one
SELECT EXISTS (SELECT 1 FROM categories WHERE parent_id = $1)::boolean;

-- name: FamilyCategoryHasSubcategories :one
SELECT EXISTS (SELECT 1 FROM categories WHERE family_id = @family_id AND parent_id = @parent_id)::boolean;

-- name: CategoryHasBudgetCategories :one
SELECT EXISTS (SELECT 1 FROM budget_categories WHERE category_id = $1)::boolean;

-- name: CategoryNameTaken :one
SELECT EXISTS (
  SELECT 1 FROM categories
  WHERE family_id = @family_id AND name = @name AND id IS DISTINCT FROM sqlc.narg(except_id)::uuid
)::boolean;

-- name: FindFamilyCategoryByName :one
SELECT id FROM categories WHERE family_id = @family_id AND name = @name LIMIT 1;

-- name: InsertCategory :one
INSERT INTO categories (name, color, lucide_icon, parent_id, family_id, created_at, updated_at)
VALUES (@name, @color, @lucide_icon, sqlc.narg(parent_id)::uuid, @family_id, @now, @now)
RETURNING id;

-- name: UpdateCategory :exec
UPDATE categories
SET name = @name, color = @color, lucide_icon = @lucide_icon, parent_id = sqlc.narg(parent_id)::uuid, updated_at = @now
WHERE id = @id;

-- Category#propagate_color_to_subcategories
-- name: PropagateCategoryColor :exec
UPDATE categories SET color = @color, updated_at = @now WHERE parent_id = @parent_id;

-- name: ReparentFamilySubcategories :exec
UPDATE categories SET parent_id = @new_parent_id
WHERE family_id = @family_id AND parent_id = @old_parent_id AND id <> @new_parent_id;

-- name: NullifySubcategories :exec
UPDATE categories SET parent_id = NULL WHERE parent_id = $1;

-- name: DeleteCategory :exec
DELETE FROM categories WHERE id = $1;

-- Transaction.reassign_category! on Category#transactions.
-- name: ReassignCategoryTransactions :many
UPDATE transactions SET category_id = sqlc.narg(new_category_id)::uuid
WHERE id IN (
  SELECT t.id FROM transactions t WHERE t.category_id = @old_category_id FOR UPDATE OF t
)
RETURNING id;

-- Transaction.reassign_category! on family.transactions.where(category_id:).
-- name: ReassignFamilyCategoryTransactions :many
UPDATE transactions SET category_id = @new_category_id
WHERE id IN (
  SELECT t.id FROM transactions t
  JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
  JOIN accounts a ON a.id = e.account_id
  WHERE a.family_id = @family_id AND t.category_id = @old_category_id
  FOR UPDATE OF t
)
RETURNING id;

-- Transaction.supersede_automatic_category_claims!
-- name: SupersedeCategoryClaims :exec
UPDATE data_enrichments
SET metadata = COALESCE(metadata, '{}'::jsonb) || '{"superseded": true}'::jsonb
WHERE enrichable_type = 'Transaction' AND enrichable_id = ANY(@ids::uuid[])
  AND attribute_name = 'category_id' AND source IN ('ai', 'bayes');

-- name: TouchTransactionEntries :exec
UPDATE entries SET updated_at = @now
WHERE entryable_type = 'Transaction' AND entryable_id = ANY(@ids::uuid[]);

-- name: GetFamilyTag :one
SELECT id, name, color FROM tags WHERE family_id = @family_id AND id = @id;

-- name: TagNameTaken :one
SELECT EXISTS (
  SELECT 1 FROM tags
  WHERE family_id = @family_id AND name = @name AND id IS DISTINCT FROM sqlc.narg(except_id)::uuid
)::boolean;

-- name: InsertTag :one
INSERT INTO tags (name, color, family_id, created_at, updated_at)
VALUES (@name, @color, @family_id, @now, @now)
RETURNING id;

-- name: UpdateTag :exec
UPDATE tags SET name = @name, color = @color, updated_at = @now WHERE id = @id;

-- Tag#move_taggings_to
-- name: MoveTaggings :exec
UPDATE taggings SET tag_id = @new_tag_id
WHERE taggings.tag_id = @old_tag_id
  AND NOT EXISTS (
    SELECT 1 FROM taggings carried
    WHERE carried.tag_id = @new_tag_id
      AND COALESCE(carried.taggable_type, '') = COALESCE(taggings.taggable_type, '')
      AND carried.taggable_id = taggings.taggable_id
  );

-- name: DeleteTaggingsOfTag :exec
DELETE FROM taggings WHERE tag_id = $1;

-- name: DeleteTag :exec
DELETE FROM tags WHERE id = $1;

-- name: GetMerchant :one
SELECT m.id, m.name, m.type, m.family_id, m.color, m.website_url, m.logo_url,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Merchant' AND asa.record_id = m.id AND asa.name = 'logo'
  )::boolean AS uploaded_logo
FROM merchants m
WHERE m.id = $1;

-- name: CountMerchantsByID :one
SELECT count(*) FROM merchants WHERE id = ANY(@ids::uuid[]);

-- Rows that keep a merchant from being deleted (foreign keys without
-- ON DELETE), or an uploaded logo, which Rails purges in a job.
-- name: MerchantDeleteBlocked :one
SELECT (
  EXISTS (SELECT 1 FROM family_merchant_associations fma WHERE fma.merchant_id = sqlc.arg(id)::uuid)
  OR EXISTS (SELECT 1 FROM recurring_transactions rt WHERE rt.merchant_id = sqlc.arg(id)::uuid)
  OR EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Merchant' AND asa.record_id = sqlc.arg(id)::uuid AND asa.name = 'logo'
  )
)::boolean;

-- name: FamilyMerchantNameTaken :one
SELECT EXISTS (
  SELECT 1 FROM merchants
  WHERE type = 'FamilyMerchant' AND family_id = @family_id AND name = @name
    AND id IS DISTINCT FROM sqlc.narg(except_id)::uuid
)::boolean;

-- name: FindFamilyMerchantByName :one
SELECT m.id, m.name, m.type, m.family_id, m.color, m.website_url, m.logo_url,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Merchant' AND asa.record_id = m.id AND asa.name = 'logo'
  )::boolean AS uploaded_logo
FROM merchants m
WHERE m.type = 'FamilyMerchant' AND m.family_id = @family_id AND m.name = @name
LIMIT 1;

-- name: InsertFamilyMerchant :one
INSERT INTO merchants (name, color, website_url, logo_url, family_id, type, created_at, updated_at)
VALUES (@name, @color, sqlc.narg(website_url), sqlc.narg(logo_url), @family_id, 'FamilyMerchant', @now, @now)
RETURNING id;

-- name: UpdateMerchant :exec
UPDATE merchants
SET name = @name, color = sqlc.narg(color), website_url = sqlc.narg(website_url), logo_url = sqlc.narg(logo_url), updated_at = @now
WHERE id = @id;

-- Entry.mark_user_modified_for_transactions! on family.transactions.where(merchant_id:).
-- name: MarkFamilyMerchantEntriesUserModified :exec
UPDATE entries SET user_modified = TRUE
WHERE entryable_type = 'Transaction' AND entryable_id IN (
  SELECT t.id FROM transactions t
  JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
  JOIN accounts a ON a.id = e.account_id
  WHERE a.family_id = sqlc.arg(family_id)::uuid AND t.merchant_id = sqlc.arg(merchant_id)::uuid
);

-- name: ReassignFamilyMerchantTransactions :exec
UPDATE transactions SET merchant_id = sqlc.narg(new_merchant_id)::uuid
WHERE id IN (
  SELECT t.id FROM transactions t
  JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
  JOIN accounts a ON a.id = e.account_id
  WHERE a.family_id = @family_id AND t.merchant_id = @old_merchant_id
);

-- name: NullifyMerchantTransactions :exec
UPDATE transactions SET merchant_id = NULL WHERE merchant_id = $1;

-- name: DeleteMerchant :exec
DELETE FROM merchants WHERE id = $1;

-- FamilyMerchantAssociation.find_or_initialize_by(...).update!(unlinked_at:)
-- name: MarkMerchantUnlinked :exec
INSERT INTO family_merchant_associations (family_id, merchant_id, unlinked_at, created_at, updated_at)
VALUES (@family_id, @merchant_id, @now, @now, @now)
ON CONFLICT (family_id, merchant_id) DO UPDATE SET unlinked_at = EXCLUDED.unlinked_at, updated_at = EXCLUDED.updated_at;

-- name: GetCategoryByID :one
SELECT id, color, parent_id FROM categories WHERE id = $1;

-- name: CategoryExists :one
SELECT EXISTS (SELECT 1 FROM categories WHERE id = $1)::boolean;
