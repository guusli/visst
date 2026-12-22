require "application_system_test_case"

class MoneyFieldCalculatorTest < ApplicationSystemTestCase
  setup do
    sign_in users(:family_admin)
    visit edit_account_path(accounts(:depository))
    # The open/closed choice lives in localStorage and survives between tests.
    execute_script("window.localStorage.clear()")
    visit edit_account_path(accounts(:depository))
    execute_script("document.querySelector(\"[data-money-field-target='amount']\").value = ''")
  end

  test "operator row stays closed until the calculator button opens it" do
    amount = find("[data-money-field-target='amount']")
    amount.click

    assert_selector "[data-money-field-target='operators']:not([data-expanded])", visible: :all
    assert_no_selector "button[aria-label='Add']"

    find("button[aria-label='Show calculator']").click

    assert_selector "[data-money-field-target='operators'][data-expanded]"
    assert_selector "button[aria-label='Add']"
    assert_selector "[data-money-field-target='amount']:focus"
    assert_selector "[data-money-field-target='amount'][placeholder='e.g. 12.50+4.30']"
  end

  test "shows the result of an expression only while one is typed" do
    amount = find("[data-money-field-target='amount']")
    preview = "[data-money-field-target='preview']"

    amount.fill_in with: "16.80"
    assert_selector preview, text: "", exact_text: true, visible: :all

    amount.fill_in with: "12.50+4.30"
    assert_selector preview, exact_text: "= 16.80"

    amount.fill_in with: "12.50+"
    assert_selector preview, text: "", exact_text: true, visible: :all
  end

  test "operator buttons build an expression and = evaluates it in place" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click

    amount.send_keys "12.50"
    find("button[aria-label='Add']").click
    amount.send_keys "4.30"
    assert_selector "[data-money-field-target='preview']", exact_text: "= 16.80"

    # The next operator keeps the result of the finished part on screen.
    find("button[aria-label='Add']").click
    assert_selector "[data-money-field-target='preview']", exact_text: "= 16.80"
    amount.send_keys :backspace

    find("button[aria-label='Calculate']").click

    assert_selector("[data-money-field-target='amount']") { |input| input.value == "16.80" }
    assert_selector "[data-money-field-target='amount']:focus"
    assert_selector "[data-money-field-target='preview']", text: "", exact_text: true, visible: :all
  end

  test "letters and other text are not entered into the amount" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    amount.send_keys "12abc+4€y.5"

    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12+4.5" }
    assert_selector "[data-money-field-target='preview']", exact_text: "= 16.50"
  end

  test "remembers an open calculator for the next amount field" do
    find("[data-money-field-target='amount']").click
    find("button[aria-label='Show calculator']").click
    assert_selector "button[aria-label='Add']"

    visit edit_account_path(accounts(:depository))
    find("[data-money-field-target='amount']").click

    assert_selector "button[aria-label='Add']"
    find("button[aria-label='Hide calculator']").click
    assert_no_selector "button[aria-label='Add']"

    visit edit_account_path(accounts(:depository))
    find("[data-money-field-target='amount']").click
    assert_no_selector "button[aria-label='Add']"
  end

  test "the row closes when focus leaves the field and opens again on return" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    assert_selector "button[aria-label='Add']"

    fill_in "Account name", with: "Everyday"
    assert_no_selector "button[aria-label='Add']"

    amount.click
    assert_selector "button[aria-label='Add']"
  end

  test "the button opens the row even when the saved choice is open and the field is unfocused" do
    execute_script("window.localStorage.setItem('moneyField.calculatorOpen', 'true')")
    visit edit_account_path(accounts(:depository))
    assert_selector "button[aria-label='Show calculator']"

    find("button[aria-label='Show calculator']").click

    assert_selector "button[aria-label='Add']"
    assert_selector "[data-money-field-target='amount']:focus"
    assert_equal "true", evaluate_script("window.localStorage.getItem('moneyField.calculatorOpen')")
  end

  test "the example and the result follow the field's currency" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click

    choose_currency "EUR"
    assert_selector "[data-money-field-target='amount'][placeholder='e.g. 12,50+4,30']"
    amount.fill_in with: "12,50+4,30"
    assert_selector "[data-money-field-target='preview']", exact_text: "= 16,80"

    amount.fill_in with: ""
    choose_currency "JPY"
    assert_selector "[data-money-field-target='amount'][placeholder='e.g. 1250+430']"
  end

  test "the row comes back after a Turbo morph resets the field's markup" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    assert_selector "button[aria-label='Add']"

    # What a morph does to the row: the server's closed, inert markup, with
    # focus still in the amount.
    execute_script <<~JS
      const row = document.querySelector("[data-money-field-target='operators']")
      row.removeAttribute("data-expanded")
      row.inert = true
      row.dispatchEvent(new CustomEvent("turbo:morph-element", { bubbles: true }))
    JS

    assert_selector "[data-money-field-target='operators'][data-expanded]:not([inert])", visible: :all
    assert_selector "button[aria-label='Hide calculator']"
  end

  test "= also evaluates a click without a press, as assistive technology sends it" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    amount.send_keys "12.50+4.30"

    execute_script("document.querySelector(\"button[aria-label='Calculate']\").click()")

    assert_selector("[data-money-field-target='amount']") { |input| input.value == "16.80" }
  end

  test "operators insert once on a click without a press, and once on a real click" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    amount.send_keys "12"

    # Assistive technology: a click alone, with detail 0.
    execute_script("document.querySelector(\"button[aria-label='Add']\").click()")
    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12+" }

    amount.send_keys "4"
    # A pointer press inserts on mousedown; its click must not insert again.
    find("button[aria-label='Multiply']").click
    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12+4*" }
  end

  test "Enter and Space on an operator button insert it once" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    amount.send_keys "12"

    # Focus on the button leaves the amount, which normalizes "12" to "12.00"
    # (as Tab to the button does); the key then inserts one operator.
    find("button[aria-label='Add']").send_keys(:enter)
    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12.00+" }

    amount.send_keys "4"
    find("button[aria-label='Subtract']").send_keys(:space)
    assert_selector("[data-money-field-target='amount']") { |input| input.value == "16.00-" }
  end

  test "an operator glyph typed into the amount is read as its operator" do
    amount = find("[data-money-field-target='amount']")
    amount.send_keys "12×4"

    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12*4" }
    assert_selector "[data-money-field-target='preview']", exact_text: "= 48.00"
    submitted = page.evaluate_script(<<~JS, amount)
      (function (input) { return new FormData(input.form).get(input.name) })(arguments[0])
    JS
    assert_equal "48.00", submitted
  end

  test "the letter x typed between numbers multiplies" do
    amount = find("[data-money-field-target='amount']")
    amount.send_keys "12x4"

    assert_selector("[data-money-field-target='amount']") { |input| input.value == "12*4" }
    assert_selector "[data-money-field-target='preview']", exact_text: "= 48.00"
  end

  test "a click alone on the calculator button from outside the field opens the row" do
    # Focus starts on the field before the amount, as after a Tab.
    page.execute_script(<<~JS)
      const amount = document.querySelector("[data-money-field-target='amount']")
      const fields = [...amount.form.querySelectorAll("input:not([type=hidden]), select, button")]
      fields[fields.indexOf(amount) - 1]?.focus()
      document.querySelector("button[aria-label='Show calculator']").click()
    JS

    assert_selector "[data-money-field-target='operators'][data-expanded]:not([inert])"
    assert_selector "[data-money-field-target='toggle'][aria-expanded='true']"
  end

  test "a held press keeps the row and the result in place until its click" do
    amount = find("[data-money-field-target='amount']")
    amount.click
    find("button[aria-label='Show calculator']").click
    amount.send_keys "12.50+4.30"
    assert_selector "[data-money-field-target='preview']", exact_text: "= 16.80"

    # Press somewhere else and hold it past the one-second fallback: focus
    # leaves (the amount evaluates to 16.80), but nothing below may move yet.
    state = evaluate_async_script <<~JS
      const done = arguments[0]
      document.body.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }))
      document.activeElement.blur()
      setTimeout(() => done({
        preview: document.querySelector("[data-money-field-target='preview']").textContent,
        expanded: document.querySelector("[data-money-field-target='operators']").hasAttribute("data-expanded")
      }), 1300)
    JS
    assert_equal({ "preview" => "= 16.80", "expanded" => true }, state)

    # Released, but its click may still follow within the grace time.
    expanded = evaluate_async_script <<~JS
      const done = arguments[0]
      document.body.dispatchEvent(new PointerEvent("pointerup", { bubbles: true }))
      setTimeout(() => done(
        document.querySelector("[data-money-field-target='operators']").hasAttribute("data-expanded")
      ), 400)
    JS
    assert expanded

    execute_script("document.body.click()")
    assert_selector "[data-money-field-target='operators']:not([data-expanded])", visible: :all
    assert_selector "[data-money-field-target='preview']", text: "", exact_text: true, visible: :all
  end

  private
    def choose_currency(code)
      find("select[name='account[currency]']").find("option[value='#{code}']").select_option
      assert_selector "[data-money-field-separator-currency-value='#{code}']"
    end
end
