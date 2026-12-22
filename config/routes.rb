require "sidekiq/web"
require "sidekiq/cron/web"

Rails.application.routes.draw do
  mount Lookbook::Engine, at: "/design-system" unless Rails.env.production?

  # Uses basic auth - see config/initializers/sidekiq.rb
  if Rails.env.development?
    mount Sidekiq::Web => "/sidekiq"
  else
    constraints SuperAdminConstraint.new do
      mount Sidekiq::Web => "/sidekiq"
    end
  end

  # Dashboard
  root "pages#dashboard"
  patch "dashboard/preferences", to: "pages#update_preferences"
  patch "dashboard/sections/:section_key/hidden", to: "pages#update_section_hidden", as: :dashboard_section_hidden

  # Authentication and users
  resource :current_session, only: %i[update]
  resource :registration, only: %i[new create]
  resources :sessions, only: %i[index new create destroy]
  post "/sessions/passkey_options", to: "passkey_sessions#options", as: :passkey_session_options
  post "/sessions/passkey", to: "passkey_sessions#create", as: :passkey_session
  match "/auth/:provider/callback", to: "sessions#openid_connect", via: %i[get post]
  match "/auth/failure", to: "sessions#failure", via: %i[get post]
  get "/auth/logout/callback", to: "sessions#post_logout"
  resource :oidc_account, only: [] do
    get :link, on: :collection
    post :create_link, on: :collection
    get :new_user, on: :collection
    post :create_user, on: :collection
  end
  resource :mfa, controller: "mfa", only: [ :new, :create ] do
    get :verify
    post :verify, to: "mfa#verify_code"
    post :webauthn_options
    post :verify_webauthn
    delete :disable
  end
  resource :password_reset, only: %i[new create edit update]
  resource :password, only: %i[edit update]
  resource :email_confirmation, only: :new

  resources :users, only: %i[update destroy] do
    patch :rule_prompt_settings, on: :member
    get :resend_confirmation_email, on: :member
  end

  resource :onboarding, only: :show do
    get :preferences, on: :collection
  end

  resources :invite_codes, only: %i[index create destroy]
  resources :invitations, only: [ :new, :create, :destroy ] do
    get :accept, on: :member
    collection do
      get  :bulk_new,    path: "bulk"
      post :bulk_create, path: "bulk"
    end
  end

  namespace :settings do
    resource :profile, only: [ :show, :destroy ]
    resource :preferences, only: %i[show update]
    resource :appearance, only: %i[show update]
    resource :hosting, only: %i[show update] do
      delete :clear_cache, on: :collection
    end
    resource :security, only: :show
    resources :webauthn_credentials, only: %i[create destroy] do
      post :options, on: :collection
    end
    resources :sso_identities, only: :destroy
    resource :providers, only: :show
  end

  # Bank connection
  resources :enable_banking_items, only: [ :new, :create, :update, :destroy ] do
    collection do
      get :callback
      post :link_accounts
      get :select_existing_account
      post :link_existing_account
    end

    member do
      post :sync
      get :select_bank
      post :authorize
      post :reauthorize
      get :setup_accounts
      post :complete_account_setup
      post :new_connection
    end
  end

  resources :syncs, only: [] do
    post :cancel, on: :member
  end
  resource :sync_schedule, only: %i[edit update]

  # Accounts
  resources :accounts, only: %i[index show destroy], shallow: true do
    member do
      post :sync
      get :logo_options
      get :sparkline
      get :activity_filters
      patch :toggle_active
      patch :toggle_exclude_from_reports
      patch :reconcile_all
      get :select_provider
      get :confirm_unlink
      delete :unlink
      delete :clear_filter
    end

    collection do
      post :sync_all
      patch :reorder
    end

    resource :sharing, only: [ :show, :update ], controller: "account_sharings"
  end

  # Convenience routes for polymorphic paths
  # Example: edit_account_path(Account.new(accountable: Depository.new)) => /depositories/123/edit
  direct :edit_account do |model, options|
    route_for "edit_#{model.accountable_name}", model, options
  end

  resources :depositories, only: %i[edit update]
  resources :credit_cards, only: %i[edit update]
  resources :loans, only: %i[edit update]

  resources :accountable_sparklines, only: :show, param: :accountable_type
  resources :currencies, only: %i[show]

  # Transactions
  namespace :transactions do
    resource :bulk_deletion, only: :create
    resource :merchant_filter, only: :show
    resource :bulk_update, only: %i[new create]
    resource :categorize, only: %i[show create] do
      patch :assign_entry, on: :collection
      get :preview_rule, on: :collection
    end
    resource :ai_categorization, only: :create
  end

  resources :transactions, only: %i[index show update destroy] do
    resource :split, only: %i[new create edit update destroy]
    resource :transfer_match, only: %i[new create destroy]
    resource :pending_duplicate_merges, only: %i[new create]
    resource :category, only: :update, controller: :transaction_categories
    resources :attachments, only: %i[show create destroy], controller: :transaction_attachments

    collection do
      delete :clear_filter
      get :filters, to: "transactions/filters#show"
    end

    member do
      post :merge_duplicate
      post :dismiss_duplicate
      post :unlock
      patch :reconcile
      patch :tags, action: :update_tags
    end
  end

  resources :transfers, only: %i[destroy show update] do
    patch :tags, action: :update_tags, on: :member
  end

  resources :valuations, only: %i[show new create update destroy] do
    post :confirm_create, on: :collection
    post :confirm_update, on: :member
  end

  direct :entry do |entry, options|
    if entry.new_record?
      route_for entry.entryable_name.pluralize, options
    else
      route_for entry.entryable_name, entry, options
    end
  end

  # Categories, tags, merchants and rules
  resources :tags, except: :show do
    resources :deletions, only: %i[new create], module: :tag
    delete :destroy_all, on: :collection
  end

  namespace :tag do
    resource :dropdown, only: :show
  end

  namespace :category do
    resource :dropdown, only: :show
  end

  resources :categories, except: :show do
    resources :deletions, only: %i[new create], module: :category

    get :merge, on: :collection
    post :perform_merge, on: :collection
    post :bootstrap, on: :collection
    patch :toggle_lock, on: :collection
    delete :destroy_all, on: :collection
  end

  resources :merchants, only: :show do
    delete :clear_filter, on: :member
  end

  resources :family_merchants, only: %i[index new create edit update destroy] do
    collection do
      get :merge
      post :perform_merge
      post :enhance
    end
  end

  resources :rules, except: :show do
    member do
      get :confirm
      post :apply
    end

    collection do
      delete :destroy_all
      patch :reorder
      get :confirm_all
      post :apply_all
      post :clear_ai_cache
    end
  end

  resources :rule_groups, only: %i[new create edit update destroy] do
    member do
      patch :reorder
      patch :activation
    end
  end

  # Infrastructure and static pages
  get "redis-configuration-error", to: "pages#redis_configuration_error"
  get "privacy", to: ENV["LEGAL_PRIVACY_URL"].present? ? redirect(ENV["LEGAL_PRIVACY_URL"]) : "pages#privacy"
  get "terms", to: ENV["LEGAL_TERMS_URL"].present? ? redirect(ENV["LEGAL_TERMS_URL"]) : "pages#terms"
  get "up" => "rails/health#show", as: :rails_health_check
  get "service-worker" => "pwa#service_worker", as: :pwa_service_worker, defaults: { format: :js }
  get "manifest" => "pwa#manifest", as: :pwa_manifest, defaults: { format: :json }
end
