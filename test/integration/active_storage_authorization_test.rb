require "test_helper"

class ActiveStorageAuthorizationTest < ActionDispatch::IntegrationTest
  setup do
    @user_a = users(:family_admin) # In dylan_family
    @user_b = users(:empty) # In empty family

    @transaction_a = transactions(:one) # Assuming it belongs to dylan_family via its entry/account
    @transaction_a.attachments.attach(
      io: StringIO.new("Family A Secret Receipt"),
      filename: "receipt.pdf",
      content_type: "application/pdf"
    )
    @attachment_a = @transaction_a.attachments.first
  end

  test "user can access attachments within their own family" do
    sign_in @user_a

    # Get the redirect URL from our controller
    get transaction_attachment_path(@transaction_a, @attachment_a)
    assert_response :redirect

    # Follow the redirect to ActiveStorage::Blobs::RedirectController
    follow_redirect!

    # In test/local environment, it will redirect again to a disk URL
    assert_response :redirect
    assert_match(/rails\/active_storage\/disk/, response.header["Location"])
  end

  test "disk service urls require authentication" do
    sign_in @user_a

    get rails_blob_path(@attachment_a)
    assert_response :redirect
    disk_url = response.location
    sign_out @user_a

    get disk_url

    assert_redirected_to new_session_url
  end

  test "a disk service url lets the browser keep an account logo for as long as the url is valid" do
    sign_in @user_a
    account = @user_a.family.accounts.first
    account.logo.attach(io: file_fixture("square-placeholder.png").open, filename: "logo.png", content_type: "image/png")

    get rails_blob_path(account.logo)
    get response.location

    assert_response :success
    cache_control = response.headers["Cache-Control"]
    assert_includes cache_control, "max-age=#{ActiveStorage.service_urls_expire_in.to_i}"
    assert_includes cache_control, "private"
    assert_includes cache_control, "immutable"
  end

  # A cached response would be served without the authorization checks.
  test "a disk service url for a protected file still has the browser ask every time" do
    sign_in @user_a

    get rails_blob_path(@attachment_a)
    get response.location

    assert_response :success
    cache_control = response.headers["Cache-Control"]
    assert_not_includes cache_control, "immutable"
    assert_includes cache_control, "must-revalidate"
  end

  test "user cannot access attachments from a different family" do
    sign_in @user_b

    # Even if they find the signed global ID (which is hard but possible),
    # the monkey patch should block them at the blob controller level.
    # We bypass our controller and go straight to the blob serving URL to test the security layer
    get rails_blob_path(@attachment_a)

    # The monkey patch raises ActiveRecord::RecordNotFound which rails converts to 404
    assert_response :not_found
  end

  test "user cannot access variants from a different family" do
    # Attach an image to test variants
    file = File.open(Rails.root.join("test/fixtures/files/square-placeholder.png"))
    @transaction_a.attachments.attach(io: file, filename: "test.png", content_type: "image/png")
    attachment = @transaction_a.attachments.last
    variant = attachment.variant(resize_to_limit: [ 100, 100 ]).processed

    sign_in @user_b

    # Straight to the representation URL
    get rails_representation_path(variant)

    assert_response :not_found
  end

  test "another user of the family cannot access attachments on an account not shared with them" do
    entry = accounts(:savings).entries.create!(
      name: "Private purchase", date: Date.current, amount: 10, currency: "USD", entryable: Transaction.new
    )
    entry.transaction.attachments.attach(io: StringIO.new("Private receipt"), filename: "private.pdf", content_type: "application/pdf")

    sign_in users(:family_member)
    get rails_blob_path(entry.transaction.attachments.first)

    assert_response :not_found
  end

  test "a file attached to a transaction stays protected when it is also a public logo" do
    @transaction_a.entry.account.logo.attach(@attachment_a.blob)

    sign_in @user_b
    get rails_blob_path(@attachment_a)

    assert_response :not_found
  end

  test "unauthenticated user is redirected before attachment access" do
    get rails_blob_path(@attachment_a)

    assert_redirected_to new_session_url
  end

  test "unattached blobs fail closed" do
    blob = ActiveStorage::Blob.create_and_upload!(
      io: StringIO.new("unattached file"),
      filename: "unattached.csv",
      content_type: "text/csv"
    )

    sign_in @user_a

    get rails_blob_path(blob)

    assert_response :not_found
  end

  test "unknown protected attachment types fail closed" do
    blob = ActiveStorage::Blob.create_and_upload!(
      io: StringIO.new("unknown protected attachment"),
      filename: "unknown.csv",
      content_type: "text/csv"
    )
    ActiveStorage::Attachment.insert!(
      {
      name: "file",
      record_type: "ProtectedAttachmentProbe",
      record_id: SecureRandom.uuid,
      blob_id: blob.id,
      created_at: Time.current
      }
    )

    with_protected_record_types("Transaction", "ProtectedAttachmentProbe") do
      sign_in @user_a

      get rails_blob_path(blob)

      assert_response :not_found
    end
  end

  test "direct uploads require authentication" do
    post rails_direct_uploads_path, params: {
      blob: {
        filename: "statement.csv",
        byte_size: 1,
        checksum: Digest::MD5.base64digest("1"),
        content_type: "text/csv"
      }
    }, as: :json

    assert_redirected_to new_session_url
  end

  test "authenticated direct uploads can create unattached blobs" do
    sign_in @user_a

    post rails_direct_uploads_path, params: {
      blob: {
        filename: "statement.csv",
        byte_size: 1,
        checksum: Digest::MD5.base64digest("1"),
        content_type: "text/csv"
      }
    }, as: :json

    assert_response :success
    assert response.parsed_body["signed_id"].present?
  end

  test "orphaned transaction attachment fails closed" do
    @attachment_a.update_columns(record_id: SecureRandom.uuid)

    sign_in @user_a

    get rails_blob_path(@attachment_a)

    assert_response :not_found
  end

  test "every attachment is either access-checked or intentionally public" do
    assert_empty unchecked_attachment_owners, "Add new attachment owners to PROTECTED_RECORD_TYPES or mark them public here"
  end

  # Tests and migrations build throwaway models with Class.new; they stay in
  # ActiveRecord::Base.descendants until garbage collected.
  test "attachment owner check skips anonymous models" do
    anonymous = Class.new(ApplicationRecord) do
      self.table_name = "accounts"
      has_one_attached :file
    end
    assert_includes ActiveRecord::Base.descendants, anonymous

    owners = assert_nothing_raised { unchecked_attachment_owners }
    # An unnamed owner would show up without a record type, as "#file".
    assert_empty owners.grep(/\A#/)
  end

  # Logos and avatars are not sensitive.
  PUBLIC_ATTACHMENTS = %w[User#profile_image Account#logo Merchant#logo].freeze

  private

    def unchecked_attachment_owners
      Rails.application.eager_load!
      app_dir = Rails.root.join("app").to_s

      ActiveRecord::Base.descendants.reject(&:abstract_class?).flat_map do |model|
        # Anonymous models have no name to look up and are never stored as an attachment's record_type.
        next [] unless model.name&.safe_constantize == model
        # Only the app's own models; framework records (Active Storage, Action Text, ...) are not served here.
        next [] unless Object.const_source_location(model.name)&.first.to_s.start_with?(app_dir)

        model.reflect_on_all_attachments.filter_map do |reflection|
          record_type = model.base_class.name
          next if record_type.in?(ActiveStorageAttachmentAuthorization::PROTECTED_RECORD_TYPES)
          next if reflection.name == :logo && record_type.end_with?("Item")

          attachment = "#{record_type}##{reflection.name}"
          attachment unless attachment.in?(PUBLIC_ATTACHMENTS)
        end
      end.uniq
    end

    def sign_out(user)
      # Deleting through the controller de-authenticates mid-loop and later
      # deletes silently no-op; destroy directly, no order to break.
      user.sessions.destroy_all
    end

    def with_protected_record_types(*types)
      previous_types = ActiveStorageAttachmentAuthorization::PROTECTED_RECORD_TYPES
      ActiveStorageAttachmentAuthorization.send(:remove_const, :PROTECTED_RECORD_TYPES)
      ActiveStorageAttachmentAuthorization.const_set(:PROTECTED_RECORD_TYPES, types.flatten.freeze)

      yield
    ensure
      ActiveStorageAttachmentAuthorization.send(:remove_const, :PROTECTED_RECORD_TYPES)
      ActiveStorageAttachmentAuthorization.const_set(:PROTECTED_RECORD_TYPES, previous_types)
    end
end
