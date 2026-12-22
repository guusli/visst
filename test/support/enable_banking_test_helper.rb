module EnableBankingTestHelper
  # A connection with an authorized session. The certificate is a placeholder:
  # tests that call the API stub the provider.
  def create_enable_banking_item(family: families(:dylan_family), **attributes)
    family.enable_banking_items.create!(
      name: "Enable Banking", country_code: "SE", application_id: "test-app-id",
      client_certificate: OpenSSL::PKey::RSA.new(2048).to_pem,
      session_id: "session", session_expires_at: 90.days.from_now, **attributes
    )
  end

  def create_enable_banking_account(item:, uid: SecureRandom.uuid, **attributes)
    item.enable_banking_accounts.create!(
      name: "Bank account", uid: uid, currency: "USD", current_balance: 100, **attributes
    )
  end

  # Links an account to a bank account of the connection.
  def link_enable_banking_account(account, item: create_enable_banking_item, **attributes)
    create_enable_banking_account(item: item, **attributes).tap do |bank_account|
      AccountProvider.create!(account: account, provider: bank_account)
    end
  end
end
