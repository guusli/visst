require "test_helper"

# The inline script re-opens the account groups a user had open before a Turbo
# navigation, so the sidebar is tall enough for its saved scrollTop. Its accepted
# group keys must cover every accountable type, or that type's group stays closed.
class SidebarScrollPreserveKeysTest < ActionDispatch::IntegrationTest
  setup do
    sign_in users(:family_admin)
  end

  # Pull the `new Set([...])` argument out of the rendered inline script.
  # Anchored on the unique GROUP_KEYS variable so we never match an unrelated
  # `new Set([...])` from another inlined script earlier in the page.
  def group_keys_from(body)
    match = body.match(/GROUP_KEYS = new Set\((\[[^\]]*\])\)/)
    assert match, "expected the sidebar scroll-preserve script's GROUP_KEYS Set in the layout"
    JSON.parse(match[1])
  end

  test "accepted group keys are derived from Accountable::TYPES" do
    get root_path
    assert_response :ok

    expected = Accountable::TYPES.map(&:underscore)
    rendered = group_keys_from(response.body)

    assert_equal expected.to_set, rendered.to_set,
      "GROUP_KEYS must equal Accountable::TYPES.map(&:underscore)"
  end
end
