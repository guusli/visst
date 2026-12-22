require "application_system_test_case"

class AccountSummaryLayoutTest < ApplicationSystemTestCase
  LOAN_START = Date.new(2018, 11, 29)
  AS_OF = Date.new(2027, 1, 15)
  PAYOFF_DATE = Date.new(2048, 11, 29)
  VIEWPORTS = { phone: [ 390, 844 ], desktop: [ 1440, 1000 ] }.freeze

  setup do
    user = users(:family_admin)
    user.family.update!(currency: "AUD")
    user.update!(show_ai_sidebar: false)
    travel_to([ Date.current, AS_OF ].max) { sign_in user }
  end

  test "the chart warning uses the full width without adding an implicit phone column" do
    travel_to AS_OF do
      account = mortgage_account
      account.update_columns(balance: 2_500_000)

      at_each_width do |width|
        visit account_path(account, period: "all_time")
        within chart_selector(account) do
          note = find("p", text: /this balance is not paid off by the original maturity/)
          grid = note.find(:xpath, "..")
          assert_grid_columns(grid, width == :phone ? 1 : 2)
          assert_full_width_note(note, grid)
        end
      end
    end
  end

  private

    def at_each_width
      browser = page.driver.browser
      VIEWPORTS.each do |width, dimensions|
        emulate_phone = width == :phone && browser.respond_to?(:execute_cdp)
        if emulate_phone
          # Chrome clamps the native window before it reaches the phone width.
          browser.execute_cdp("Emulation.setDeviceMetricsOverride", width: dimensions.first, height: dimensions.last,
                              deviceScaleFactor: 1, mobile: false)
        else
          page.current_window.resize_to(*dimensions)
        end
        if width == :phone
          assert_equal dimensions.first, page.evaluate_script("window.innerWidth"), "Expected the phone viewport width"
        end
        yield width
      ensure
        browser.execute_cdp("Emulation.clearDeviceMetricsOverride") if emulate_phone
      end
    end

    def set_purchase_values(account, balance:, purchase_price:)
      account.update_columns(balance: balance, currency: "AUD")
      account.entries.create!(
        name: "Purchase", date: 1.year.ago.to_date, amount: purchase_price, currency: "AUD",
        entryable: Valuation.new(kind: "opening_anchor")
      )
    end

    def mortgage_account
      account = accounts(:loan)
      account.update_columns(currency: "AUD")
      account.loan.update!(
        subtype: "mortgage", start_date: LOAN_START, initial_balance: 1_250_000,
        interest_rate: 5.25, term_months: 360
      )
      account.entries.create!(
        name: "Drawdown", date: LOAN_START, amount: 1_250_000, currency: "AUD",
        entryable: Valuation.new(kind: "opening_anchor")
      )
      last_payment = account.loan.amortization_schedule.payments.reverse.find { |payment| payment.date <= AS_OF }
      account.update_columns(balance: last_payment.ending_balance.amount)
      account.reload
    end

    def aud(amount)
      Money.new(amount, "AUD").format
    end

    def chart_selector(account)
      "##{ActionView::RecordIdentifier.dom_id(account, :chart)}"
    end

    def within_active_tab(tab, &block)
      within "[data-testid='account-details']" do
        selected_tab = find("[role='tab'][data-id='#{tab}'][aria-selected='true']", visible: true)
        within "[role='tabpanel'][id='#{selected_tab['aria-controls']}']", visible: true, &block
      end
    end

    def assert_summary_grid(columns, amounts, dates: {})
      viewport_width = page.evaluate_script("window.innerWidth")
      amounts.merge(dates).each do |title, expected|
        heading = find("h4", exact_text: title)
        money = amounts.key?(title)
        text_match = money ? { exact_text: expected } : { text: expected }
        value = heading.find(:xpath, "..").find(".text-xl", **text_match, visible: true)
        assert value.evaluate_script("this.clientWidth > 0 && this.scrollWidth <= this.clientWidth"),
               "Expected #{title} (#{value.text}) to fit its card at #{viewport_width}px"
        if money && viewport_width == VIEWPORTS[:phone].first
          assert value.evaluate_script("this.scrollHeight <= Math.ceil(parseFloat(getComputedStyle(this).lineHeight))"),
                 "Expected #{title} (#{value.text}) to stay on one line at #{viewport_width}px"
        end
      end

      grid = find("h4", exact_text: amounts.keys.first).find(:xpath, "../..")
      assert_grid_columns(grid, columns)
      grid
    end

    def assert_grid_columns(grid, columns)
      tracks = grid.evaluate_script("getComputedStyle(this).gridTemplateColumns")
      assert grid.evaluate_script("this.clientWidth > 0 && this.scrollWidth <= this.clientWidth"),
             "Expected all grid content to fit its width"
      assert_equal columns, tracks.split.size, "Expected #{columns} grid columns, got #{tracks}"
    end

    def assert_full_width_note(note, grid)
      assert_in_delta grid.evaluate_script("this.getBoundingClientRect().width"),
                      note.evaluate_script("this.getBoundingClientRect().width"), 1,
                      "Expected chart note to span all columns"
    end
end
