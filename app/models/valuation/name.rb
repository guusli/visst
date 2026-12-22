class Valuation::Name
  def initialize(valuation_kind, accountable_type)
    @valuation_kind = valuation_kind
    @accountable_type = accountable_type
  end

  # Returns the stable English name persisted for this valuation type.
  def to_s
    case valuation_kind
    when "opening_anchor"
      opening_anchor_name
    when "current_anchor"
      current_anchor_name
    else
      recon_name
    end
  end

  # Returns the I18n key suffix for this valuation type and account type.
  def translation_key
    case valuation_kind
    when "opening_anchor"
      opening_anchor_translation_key
    when "current_anchor"
      current_anchor_translation_key
    else
      reconciliation_translation_key
    end
  end

  # Returns the I18n key suffix for a reconciliation that a provider sync left
  # behind (see Account::CurrentBalanceManager#preserve_anchor_as_reconciliation_if_stale).
  def synced_translation_key
    case accountable_type
    when "Loan" then :synced_principal
    else :synced_balance
    end
  end

  private
    attr_reader :valuation_kind, :accountable_type

    # Selects the persisted name for an opening balance valuation.
    def opening_anchor_name
      case accountable_type
      when "Loan"
        "Original principal"
      else
        "Opening balance"
      end
    end

    # Selects the persisted name for a provider-managed current valuation.
    def current_anchor_name
      case accountable_type
      when "Loan"
        "Current loan balance"
      else
        "Current balance"
      end
    end

    # Selects the persisted name for a manual reconciliation valuation.
    def recon_name
      case accountable_type
      when "Loan"
        "Manual principal update"
      else
        "Manual balance update"
      end
    end

    # Selects the translation key for an opening balance valuation.
    def opening_anchor_translation_key
      case accountable_type
      when "Loan" then :original_principal
      else :opening_balance
      end
    end

    # Selects the translation key for a provider-managed current valuation.
    def current_anchor_translation_key
      case accountable_type
      when "Loan" then :current_loan_balance
      else :current_balance
      end
    end

    # Selects the translation key for a manual reconciliation valuation.
    def reconciliation_translation_key
      case accountable_type
      when "Loan" then :manual_principal_update
      else :manual_balance_update
      end
    end
end
