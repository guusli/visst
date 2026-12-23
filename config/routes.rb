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
  resource :password_reset, only: %i[new create edit update]
  resource :password, only: %i[edit update]
  resource :email_confirmation, only: :new

  resources :users, only: %i[update destroy] do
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

  # The new frontend. Its files are under public/next, its pages are in frontend/src/main.tsx.
  get "next", to: "frontend#show"
  get "next/transactions", to: "frontend#show"
  get "next/categorize", to: "frontend#show"
  get "next/categories", to: "frontend#show"
  get "next/tags", to: "frontend#show"
  get "next/merchants", to: "frontend#show"
  get "next/accounts(/:id)", to: "frontend#show"
  get "next/settings(/:section)", to: "frontend#show"

  # JSON API, described in docs/api/openapi.yml
  namespace :api do
    namespace :v1 do
      resource :me, only: %i[show update destroy], controller: :me do
        put :password, action: :update_password
        put :picture, action: :update_picture
        delete :picture, action: :destroy_picture
        resources :passkeys, only: %i[index create destroy], controller: "/api/v1/passkeys" do
          post :options, on: :collection
        end
      end
      delete :session, to: "me#destroy_session"
      resource :family, only: %i[show update], controller: :family do
        delete "members/:id", action: :destroy_member
        post :invitations, action: :create_invitation
        delete "invitations/:id", action: :destroy_invitation
        post :clear_cache
      end
      resource :server_settings, only: %i[show update]
      resource :sync, only: %i[show create destroy]
      resources :bank_connections, only: %i[index create update destroy] do
        get :banks, on: :member
        post :authorize, on: :member
        post :accounts, on: :member, action: :set_up_accounts
        resource :sync, only: %i[create destroy]
      end
      resources :categories, only: %i[index create update destroy] do
        post :merge, on: :collection
        post :defaults, on: :collection
      end
      resources :tags, only: %i[index create update destroy]
      resources :merchants, only: %i[index create update destroy] do
        post :merge, on: :collection
        put :logo, on: :member, action: :update_logo
        delete :logo, on: :member, action: :destroy_logo
      end
      resources :accounts, only: %i[index show update destroy] do
        get :balances, on: :member
        delete :bank_link, on: :member, action: :unlink
        resource :sync, only: :create
        resource :sharing, only: %i[show update], controller: :account_sharings
        resources :balance_updates, only: %i[index create]
      end
      resources :balance_updates, only: %i[update destroy]
      resource :dashboard, only: :show, controller: :dashboard
      resources :transactions, only: %i[index show update destroy] do
        collection do
          get :uncategorized, to: "uncategorized_transactions#show"
          post :auto_categorize, to: "uncategorized_transactions#auto_categorize"
          post :bulk_update
          post :bulk_delete
        end
        member do
          post :unlock
          put :split
          delete :split, action: :unsplit
          post :attachments, to: "transaction_attachments#create"
          get "attachments/:attachment_id", to: "transaction_attachments#show"
          delete "attachments/:attachment_id", to: "transaction_attachments#destroy"
          get :transfer_candidates, to: "transaction_transfers#index"
          put :transfer, to: "transaction_transfers#create"
          delete :transfer, to: "transaction_transfers#destroy"
          get :duplicate_candidates, to: "transaction_duplicates#index"
          post :merge, to: "transaction_duplicates#create"
          post :dismiss_duplicate, to: "transaction_duplicates#dismiss"
        end
      end
    end
  end

  # Transactions
  namespace :transactions do
    resource :bulk_deletion, only: :create
    resource :merchant_filter, only: :show
    resource :bulk_update, only: %i[new create]
    resource :categorize, only: %i[show create] do
      patch :assign_entry, on: :collection
    end
    resource :ai_categorization, only: :create
  end

  resources :transactions, only: %i[index show update destroy] do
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

  # Categories, tags and merchants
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
