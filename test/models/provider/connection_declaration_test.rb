# frozen_string_literal: true

require "test_helper"

class Provider::ConnectionDeclarationTest < ActiveSupport::TestCase
  test "every registered adapter declares its connection" do
    undeclared = Provider::Factory.registered_adapters.reject(&:connection_declaration)

    assert_empty undeclared.map(&:name)
  end

  test "each declaration names a family connection and its accounts association" do
    Provider::Factory.connection_declarations.each do |declaration|
      family_association = Family.reflect_on_association(declaration[:association])
      assert family_association, "Family has no #{declaration[:association]} for #{declaration[:key]}"
      assert_equal declaration[:type], family_association.klass.name

      item_class = declaration[:type].constantize
      assert item_class.reflect_on_association(declaration[:accounts]),
             "#{declaration[:type]} has no #{declaration[:accounts]}"
      if declaration[:linked_accounts]
        assert item_class.reflect_on_association(declaration[:linked_accounts]),
               "#{declaration[:type]} has no #{declaration[:linked_accounts]}"
      end
    end
  end

  # File order is not key order once a key is a prefix of another followed by a
  # digit ("foo2_adapter.rb" sorts before "foo_adapter.rb"), so the order must
  # come from the keys, not the directory listing.
  test "declarations are sorted by key whatever order the adapter files arrive in" do
    files = Provider::Factory.send(:adapter_files)
    Provider::Factory.stubs(:adapter_files).returns(files.reverse)

    keys = Provider::Factory.connection_declarations.map { |declaration| declaration[:key] }

    assert_equal keys.sort, keys
  end

  test "a provider names itself once, outside its metadata" do
    adapter = Class.new(Provider::Base)

    error = assert_raises(ArgumentError) do
      adapter.declares_connection key: "gocardless", name: "GoCardless", metadata: { name: "Other", kinds: %w[Bank] }
    end
    assert_match "gocardless", error.message
    assert_raises(ArgumentError) { adapter.declares_connection key: "gocardless", name: "GoCardless", metadata: { key: "x" } }
    assert_nil adapter.metadata_declaration
  end

  test "an adapter that fails to load leaves the other declarations listed" do
    expected = Provider::Factory.connection_declarations.map { |declaration| declaration[:key] }
    files = Provider::Factory.send(:adapter_files)
    Provider::Factory.stubs(:adapter_files).returns(files + [ "MissingProviderAdapter" ])

    keys = Provider::Factory.connection_declarations.map { |declaration| declaration[:key] }

    assert_includes keys, "enable_banking"
    assert_equal expected, keys
  end

  test "a list query may be scope names or a lambda, and an unknown list is rejected" do
    adapter = Class.new(Provider::Base)
    adapter.declares_connection(key: "enable_banking", name: "Enable Banking", lists: { settings_page: %i[active ordered] })
    items = families(:dylan_family).enable_banking_items

    assert_equal items.active.ordered.to_sql, adapter.connection_declaration[:lists][:settings_page].call(items).to_sql
    assert_equal items.ordered.to_sql, adapter.connection_declaration[:lists][:settings_panel].call(items).to_sql
    assert_raises(ArgumentError) { adapter.declares_connection(key: "enable_banking", name: "Enable Banking", lists: { settings_pages: %i[ordered] }) }
  end

  test "a connection is on /accounts, ordered with its logo and accounts, unless it opts out" do
    adapter = Class.new(Provider::Base)
    adapter.declares_connection(key: "enable_banking", name: "Enable Banking")
    items = families(:dylan_family).enable_banking_items

    assert_equal query_shape(items.ordered.with_attached_logo.includes(:enable_banking_accounts)),
                 query_shape(adapter.connection_declaration[:lists][:accounts_index].call(items))

    adapter.declares_connection(key: "enable_banking", name: "Enable Banking", lists: { accounts_index: nil })
    assert_nil adapter.connection_declaration[:lists][:accounts_index]
    assert_raises(ArgumentError) { adapter.declares_connection(key: "enable_banking", name: "Enable Banking", lists: { settings_panel: nil }) }
  end

  private

    # A relation by its query and preloads.
    def query_shape(items)
      [ items.to_sql, items.includes_values ]
    end
end
