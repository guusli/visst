require "test_helper"

# In every supported setup, each place that shows or starts an AI feature gives the same answer
# as Ai.available?.
class AiAgreementTest < ActionDispatch::IntegrationTest
  include AiLegacySetups

  setup do
    sign_in @user = users(:family_admin)
    @family = @user.family
    merchant = ProviderMerchant.create!(name: "Agreement Test Shop", source: "enable_banking")
    transactions(:one).update_columns(merchant_id: merchant.id)
  end

  SETUPS.each_key do |id|
    test "every entry point agrees with the router in setup #{id} (#{SETUPS[id].first})" do
      with_self_hosting do
        in_ai_setup(id, family: @family) do
          Current.session = @user.sessions.order(:created_at).last
          answers.each do |entry, (feature, shown)|
            assert_equal Ai.available?(feature, family: @family, user: @user), shown, entry
          end
        end
      end
    end
  end

  private
    # entry point => [feature, whether it's shown or offered]
    def answers
      get family_merchants_path
      assert_response :success
      enhance_shown = response.body.include?(enhance_family_merchants_path)

      offered = Rule::Registry::TransactionResource.new(Rule.new(family: @family, resource_type: "transaction")).action_executors.map(&:key)

      {
        enhance_button: [ :enhance_merchants, enhance_shown ],
        categorize_rule_action: [ :categorize, offered.include?("auto_categorize") ],
        detect_merchants_rule_action: [ :detect_merchants, offered.include?("auto_detect_merchants") ]
      }
    end
end
