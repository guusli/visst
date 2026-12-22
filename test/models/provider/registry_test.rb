require "test_helper"

class Provider::RegistryTest < ActiveSupport::TestCase
  test "providers leaves out one that has no API key" do
    with_env_overrides("TWELVE_DATA_API_KEY" => nil) do
      Setting.stubs(:twelve_data_api_key).returns(nil)

      assert_equal [ Provider::YahooFinance, Provider::Frankfurter ],
                   Provider::Registry.for_concept(:exchange_rates).providers.map(&:class)
    end
  end

  test "get_provider returns nil when the provider is not configured" do
    with_env_overrides("TWELVE_DATA_API_KEY" => nil) do
      Setting.stubs(:twelve_data_api_key).returns(nil)

      assert_nil Provider::Registry.for_concept(:exchange_rates).get_provider(:twelve_data)
    end
  end

  test "an empty environment variable falls back to the setting" do
    with_env_overrides("TWELVE_DATA_API_KEY" => "") do
      Setting.stubs(:twelve_data_api_key).returns("key-from-setting")

      assert_instance_of Provider::TwelveData, Provider::Registry.get_provider(:twelve_data)
    end
  end

  test "get_provider raises when the concept has no such provider" do
    error = assert_raises(Provider::Registry::Error) do
      Provider::Registry.for_concept(:exchange_rates).get_provider(:nonexistent)
    end

    assert_match(/Provider 'nonexistent' not found for concept: exchange_rates/, error.message)
  end
end
