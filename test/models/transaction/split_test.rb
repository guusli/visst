require "test_helper"

class Transaction::SplitTest < ActiveSupport::TestCase
  include EntriesTestHelper

  setup do
    @entry = create_transaction(account: accounts(:depository), name: "Mortgage", amount: 100)
    @split = Transaction::Split.new(@entry)
  end

  test "parts replace the original in totals" do
    save_parts [ "A", 130 ], [ "Refund", -30 ]

    assert @entry.reload.excluded?
    assert @entry.protected_from_sync?
    counted = @entry.account.entries.excluding_split_parents.where(name: %w[A Refund Mortgage])
    assert_equal [ 130, -30 ], counted.order(amount: :desc).pluck(:amount)
    assert @split.parts.all? { |part| part.date == @entry.date && part.currency == @entry.currency }
  end

  test "a chosen category is kept from automatic categorization" do
    @split.save!([ { name: "A", amount: 60, category_id: categories(:food_and_drink).id }, { name: "B", amount: 40, category_id: nil } ])

    assert_equal [ true, false ], @split.parts.map { |part| part.transaction.locked?(:category_id) }
  end

  test "parts keep the original's exchange rate and kind" do
    @entry.transaction.update!(exchange_rate: 1.5, kind: "one_time")
    save_parts [ "A", 60 ], [ "B", 40 ]

    assert_equal [ [ 1.5, "one_time" ] ], @split.parts.map { |part| [ part.transaction.exchange_rate, part.transaction.kind ] }.uniq
  end

  test "pending transactions, transfers and excluded ones can't be split" do
    @entry.transaction.update!(kind: "funds_movement")
    assert_refused("not_possible") { save_parts [ "A", 60 ], [ "B", 40 ] }
    @entry.transaction.update!(kind: "standard", extra: { "enable_banking" => { "pending" => true } })
    assert_refused("not_possible") { save_parts [ "A", 60 ], [ "B", 40 ] }
    @entry.transaction.update!(extra: {})
    @entry.update!(excluded: true)
    assert_refused("not_possible") { save_parts [ "A", 60 ], [ "B", 40 ] }
  end

  test "a part that is a transfer keeps its amount and can't be removed" do
    save_parts [ "Principal", 60 ], [ "Interest", 40 ]
    principal, interest = @split.parts.to_a
    link_split_part_to_loan(principal, status: "pending").confirm!

    assert_refused("part_is_transfer") { @split.remove! }
    assert_refused("part_is_transfer") { save_parts [ "A", 50, principal ], [ "B", 50, interest ] }
    assert_refused("part_is_transfer") { save_parts [ "A", 60 ], [ "B", 40, interest ] }
    save_parts [ "Principal", 60, principal ], [ "Interest", 30, interest ], [ "Fee", 10 ]

    assert_equal %w[Principal Interest Fee], @split.parts.pluck(:name)
    assert principal.reload.transaction.transfer?
  end

  test "a suggested transfer doesn't stop the split from being removed" do
    save_parts [ "Principal", 60 ], [ "Interest", 40 ]
    transfer = link_split_part_to_loan(@split.parts.first, status: "pending")

    @split.remove!

    assert_not Transfer.exists?(transfer.id)
    assert_not @entry.reload.excluded?
  end

  test "deleting the original deletes its parts, which can't be deleted alone" do
    save_parts [ "A", 60 ], [ "B", 40 ]
    part = @split.parts.first

    assert_not part.destroy
    @entry.reload.destroy!
    assert_not Entry.exists?(part.id)
  end

  private
    # Each part is [ name, amount, existing entry ].
    def save_parts(*parts)
      @split.save!(parts.map { |name, amount, existing| { id: existing&.id, name: name, amount: amount, category_id: nil } })
    end

    def assert_refused(reason, &block)
      assert_equal reason, assert_raises(Transaction::Split::Refused, &block).message
    end
end
