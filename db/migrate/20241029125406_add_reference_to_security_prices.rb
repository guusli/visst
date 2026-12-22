class AddReferenceToSecurityPrices < ActiveRecord::Migration[7.2]
  def change
    add_reference :security_prices, :security, foreign_key: true, type: :uuid

    reversible do |dir|
      dir.up do
        execute <<~SQL
          UPDATE security_prices SET security_id = securities.id
          FROM securities WHERE securities.ticker = security_prices.ticker
        SQL
      end
    end
  end
end
