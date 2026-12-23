# Sends the user to their bank through Enable Banking, and recognizes them when
# they come back. The Rails pages and the API both start it, and both return to
# EnableBankingItemsController#callback, the address registered with Enable Banking.
module BankAuthorization
  extend ActiveSupport::Concern
  include SafeProviderRedirect

  OAUTH_STATE_SESSION_KEY = :enable_banking_oauth_states
  MAX_PENDING_OAUTH_STATES = 5
  # Starts the state of a login that began in the new frontend, so the callback
  # goes back there.
  NEW_FRONTEND_STATE_PREFIX = "next-".freeze
  # Authorization URLs from Enable Banking are followed only on these hosts
  # (or their subdomains), over HTTPS. See SafeProviderRedirect.
  TRUSTED_ENABLE_BANKING_HOSTS = %w[
    enablebanking.com
    api.enablebanking.com
    auth.enablebanking.com
  ].freeze

  private
    # Returns the address of the bank's page. A new connection copies the
    # credentials of `item`.
    def start_bank_authorization(item, aspsp_name:, country_code:, psu_type:, new_connection:, state_prefix: "")
      pending_connection = pending_connection_for(item, aspsp_name, country_code) if new_connection
      target_item = if new_connection
        pending_connection || Current.family.enable_banking_items.create!(
          name: "Enable Banking Connection",
          aspsp_name: aspsp_name,
          country_code: country_code,
          application_id: item.application_id,
          client_certificate: item.client_certificate
        )
      else
        item
      end

      # Capture PSU IP for use in background sync PSU headers
      target_item.update(last_psu_ip: request.remote_ip) if request.remote_ip.present?

      # begin_authorization! re-fetches ASPSP metadata and auto-selects the best
      # auth method (REDIRECT > DECOUPLED > EMBEDDED). Decoupled/MFA banks proceed
      # through Enable Banking's hosted SCA page rather than being blocked.
      with_oauth_state_for(target_item, supersede: pending_connection.present?, prefix: state_prefix) do |state|
        target_item.begin_authorization!(
          aspsp_name: aspsp_name,
          redirect_url: enable_banking_callback_url,
          state: state,
          psu_type: psu_type,
          language: bank_page_language
        )
      end
    end

    # Renews an expired session. Goes through the shared path so it re-selects
    # the same auth method (decoupled banks included) instead of falling back to
    # a default.
    def restart_bank_authorization(item, state_prefix: "")
      with_oauth_state_for(item, supersede: false, prefix: state_prefix) do |state|
        item.begin_authorization!(redirect_url: enable_banking_callback_url, state: state, language: bank_page_language)
      end
    end

    def bank_page_language
      I18n.locale.to_s.split("-").first
    end

    def enable_banking_callback_url
      helpers.enable_banking_callback_url
    end

    # The connection is created before the bank's page opens, so a later click
    # on the same bank, a back-and-retry or a failed start would leave an empty
    # connection behind. An earlier attempt at this bank with the same
    # credentials that never came back from it (no session, no accounts) is
    # reused instead. Other banks keep their own connection. Only attempts
    # started in this browser session qualify: two browsers of one family
    # sharing a pending connection could both complete on it.
    def pending_connection_for(item, aspsp_name, country_code)
      Current.family.enable_banking_items.active
        .where(id: pending_oauth_states.values)
        .where(
          aspsp_name: aspsp_name,
          session_id: nil,
          application_id: item.application_id,
          country_code: country_code,
          client_certificate: item.client_certificate
        )
        .where.missing(:enable_banking_accounts)
        .ordered
        .first
    end

    # Pending states map state => item id, so parallel flows (two tabs) each
    # keep their own entry. Only the newest few are kept.
    #
    # Yields a new state to the block that starts the flow, and records it only
    # once the flow got a trusted provider URL. A reused pending connection
    # (supersede) then keeps only that newest flow: two logins finishing on one
    # connection would leave the first one's accounts attached to the second
    # one's session. Its older states go before the cap applies, so they never
    # push out another login still open. A start that fails, or returns an
    # untrusted URL, leaves the map as it was, so the login still open can
    # complete; only a connection with no state yet gets this one, so a retry
    # finds it for reuse.
    def with_oauth_state_for(item, supersede:, prefix:)
      state = prefix + SecureRandom.urlsafe_base64(32)
      pending = pending_oauth_states
      started = false
      redirect_url = yield(state)
      started = trusted_provider_url?(redirect_url, TRUSTED_ENABLE_BANKING_HOSTS)
      redirect_url
    ensure
      if started || !pending.value?(item.id)
        pending = pending.reject { |_, item_id| item_id == item.id } if started && supersede
        write_pending_oauth_states(pending.merge(state => item.id))
      end
    end

    def write_pending_oauth_states(pending)
      session[OAUTH_STATE_SESSION_KEY] = pending.to_a.last(MAX_PENDING_OAUTH_STATES).to_h
    end

    # An entry is removed only when it matches, so a stray callback with a
    # made-up state cannot cancel a real flow in progress.
    def consume_oauth_state(state)
      pending = pending_oauth_states
      matched = pending.keys.find { |candidate| ActiveSupport::SecurityUtils.secure_compare(candidate, state.to_s) }
      return unless matched

      item_id = pending.delete(matched)
      session[OAUTH_STATE_SESSION_KEY] = pending
      Current.family.enable_banking_items.find_by(id: item_id)
    end

    def pending_oauth_states
      pending = session[OAUTH_STATE_SESSION_KEY]
      pending.is_a?(Hash) ? pending.to_h : {}
    end
end
