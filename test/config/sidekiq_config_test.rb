require "test_helper"

class SidekiqConfigTest < ActiveSupport::TestCase
  test "RAILS_MAX_THREADS sizes the worker, three threads by default" do
    with_env_overrides("RAILS_MAX_THREADS" => nil) { assert_equal 3, sidekiq_config[:concurrency] }
    with_env_overrides("RAILS_MAX_THREADS" => "5") { assert_equal 5, sidekiq_config[:concurrency] }
  end

  test "every job's queue is worked" do
    Rails.application.eager_load!
    queues = sidekiq_config[:queues].map(&:first)

    ApplicationJob.descendants.each do |job|
      next if job.queue_name.is_a?(Proc)
      assert_includes queues, job.queue_name, "#{job.name} is queued where no worker looks"
    end
  end

  private
    def sidekiq_config
      erb = ERB.new(Rails.root.join("config/sidekiq.yml").read, trim_mode: "-")
      YAML.safe_load(erb.result, permitted_classes: [ Symbol ], aliases: true).deep_symbolize_keys
    end
end
