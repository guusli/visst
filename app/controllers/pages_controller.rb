class PagesController < ApplicationController
  include Periodable

  # Per-widget dashboard layout defaults the masonry packer reads.
  #   col_span:     "single" | "full" (full spans both columns in 2-col mode)
  #   width_toggle: whether users may override the span
  DASHBOARD_SECTION_LAYOUTS = {
    "cashflow_sankey" => { col_span: "full", width_toggle: true },
    "outflows_donut"  => { col_span: "single" }
  }.freeze

  # Query params that shape what the dashboard shows without being saved
  # anywhere. Customize mode carries them along.
  DASHBOARD_VIEW_PARAMS = [ :start_date, :end_date ].freeze

  skip_authentication only: %i[redis_configuration_error privacy terms]

  def dashboard
    @accounts = Current.user.accessible_accounts.visible.with_attached_logo

    @dashboard_view_params = dashboard_view_params
    @dashboard_sections, @hidden_dashboard_sections = build_dashboard_sections
    @customizing_dashboard = params[:customize].present?
    @just_hidden_section = params[:hidden_section]
    @just_shown_section = params[:shown_section]

    @breadcrumbs = [ [ t("breadcrumbs.home"), root_path ], [ t("breadcrumbs.dashboard"), nil ] ]
  end

  def update_preferences
    saved = Current.user.update_dashboard_preferences(preferences_params, laid_out_order: ordered_dashboard_section_keys)

    # Grouping, collapse, and layout save with a JSON PATCH and expect an empty
    # 200. The comparison toggle is an HTML form so the dashboard can re-render
    # the chart that the preference reveals.
    if dashboard_preference_json_request?
      head(saved ? :ok : :unprocessable_entity)
    elsif saved
      redirect_back fallback_location: root_path, status: :see_other
    else
      head :unprocessable_entity
    end
  end

  def update_section_hidden
    section_key = params[:section_key]
    return head :not_found unless DASHBOARD_SECTION_LAYOUTS.key?(section_key)

    hidden = ActiveModel::Type::Boolean.new.cast(params[:hidden])
    Current.user.update_dashboard_section_hidden(section_key, hidden)
    # Two param names rather than one, so hiding a widget and adding it back
    # never redirect to the same URL: Turbo morphs a same-URL visit as a
    # refresh, and a morph doesn't apply the autofocus that keeps keyboard
    # users on the widget they just changed.
    changed = hidden ? { hidden_section: section_key } : { shown_section: section_key }
    redirect_to root_path(dashboard_view_params.merge(customize: true, **changed)), status: :see_other
  end

  def redis_configuration_error
    render layout: "blank"
  end

  def privacy
    render layout: "blank"
  end

  def terms
    render layout: "blank"
  end

  private
    def preferences_params
      prefs = params.require(:preferences)
      {}.tap do |permitted|
        permitted["collapsed_sections"] = prefs[:collapsed_sections].to_unsafe_h if prefs[:collapsed_sections].respond_to?(:to_unsafe_h)
        permitted["section_order"] = prefs[:section_order] if prefs[:section_order].is_a?(Array)
        permitted["dashboard_section_layout"] = prefs[:dashboard_section_layout].to_unsafe_h if prefs[:dashboard_section_layout].respond_to?(:to_unsafe_h)
      end
    end

    # Fetch callers send JSON without an Accept header, which Rails would
    # otherwise treat as HTML and redirect.
    def dashboard_preference_json_request?
      request.format.json? || request.media_type == "application/json"
    end

    def dashboard_view_params
      params.permit(*DASHBOARD_VIEW_PARAMS).to_h
    end

    # Each widget builds its own data, so a hidden widget's builder is never
    # called and its queries never run.
    def dashboard_section_builders
      {
        "cashflow_sankey" => -> {
          {
            key: "cashflow_sankey",
            title: "pages.dashboard.cashflow_sankey.title",
            partial: "pages/dashboard/cashflow_sankey",
            layout: section_layout("cashflow_sankey"),
            locals: { sankey_data: cashflow_sankey_data, period: @period },
            visible: @accounts.any?,
            collapsible: true
          }
        },
        "outflows_donut" => -> {
          outflows_data = build_outflows_donut_data(dashboard_net_totals)
          {
            key: "outflows_donut",
            title: "pages.dashboard.outflows_donut.title",
            partial: "pages/dashboard/outflows_donut",
            layout: section_layout("outflows_donut"),
            locals: { outflows_data: outflows_data, period: @period },
            visible: @accounts.any? && outflows_data[:categories].present?,
            collapsible: true
          }
        }
      }
    end

    # Just enough for the hidden list, without running the widget's queries.
    # Widgets whose data depends on the period stay on offer, since another
    # period may have something to show.
    def hidden_dashboard_section(key)
      { key: key, title: "pages.dashboard.#{key}.title", visible: @accounts.any? }
    end

    def dashboard_income_statement
      @dashboard_income_statement ||= Current.family.income_statement
    end

    def dashboard_net_totals
      @dashboard_net_totals ||= dashboard_income_statement.net_category_totals(period: @period)
    end

    def cashflow_sankey_data
      build_cashflow_sankey_data(
        dashboard_net_totals,
        dashboard_income_statement.income_totals(period: @period),
        dashboard_income_statement.expense_totals(period: @period),
        Current.family.currency
      )
    end

    def build_dashboard_sections
      hidden_keys = Current.user.dashboard_hidden_sections
      builders = dashboard_section_builders
      sections = ordered_dashboard_section_keys.filter_map do |key|
        hidden_keys.include?(key) ? hidden_dashboard_section(key) : builders.fetch(key).call
      end

      # Returns [shown, hidden]. Sections with nothing to show are dropped
      # first, so the hidden list never offers back a widget that wouldn't
      # appear once re-added.
      hidden, shown = sections.select { |s| s[:visible] }.partition { |s| hidden_keys.include?(s[:key]) }
      [ shown, hidden ]
    end

    # The order the dashboard lays its widgets out in: the user's saved order,
    # then any widget missing from it (future-proofing).
    def ordered_dashboard_section_keys
      keys = dashboard_section_builders.keys
      saved = Current.user.dashboard_section_order & keys
      saved + (keys - saved)
    end

    # A section's default layout, with the user's width override where allowed.
    def section_layout(key)
      layout = DASHBOARD_SECTION_LAYOUTS.fetch(key)
      user_span = Current.user.dashboard_section_width(key) if layout[:width_toggle]
      %w[single full].include?(user_span) ? layout.merge(col_span: user_span) : layout
    end

    def build_cashflow_sankey_data(net_totals, income_totals, expense_totals, currency)
      nodes = []
      links = []
      node_indices = {}

      add_node = ->(unique_key, display_name, value, percentage, color, filter_value = nil) {
        node_indices[unique_key] ||= begin
          nodes << { id: unique_key, name: display_name, filter_value: filter_value, value: value.to_f.round(2), percentage: percentage.to_f.round(1), color: color }
          nodes.size - 1
        end
      }

      total_income = net_totals.total_net_income.to_f.round(2)
      total_expense = net_totals.total_net_expense.to_f.round(2)

      # Central Cash Flow node, sized to whichever side is larger so a deficit
      # (outflows above income) still balances
      capacity = [ total_income, total_expense ].max
      cash_flow_idx = add_node.call("cash_flow_node", "Cash Flow", capacity, 100.0, "var(--color-success)")

      # Build netted subcategory data from raw totals
      net_subcategories_by_parent = build_net_subcategories(expense_totals, income_totals)

      # Process net income categories (flow: subcategory -> parent -> cash_flow)
      process_net_category_nodes(
        categories: net_totals.net_income_categories,
        total: total_income,
        prefix: "income",
        net_subcategories_by_parent: net_subcategories_by_parent,
        add_node: add_node,
        links: links,
        cash_flow_idx: cash_flow_idx,
        flow_direction: :inbound
      )

      # Process net expense categories (flow: cash_flow -> parent -> subcategory)
      process_net_category_nodes(
        categories: net_totals.net_expense_categories,
        total: total_expense,
        prefix: "expense",
        net_subcategories_by_parent: net_subcategories_by_parent,
        add_node: add_node,
        links: links,
        cash_flow_idx: cash_flow_idx,
        flow_direction: :outbound
      )

      # Surplus/Deficit
      net = (total_income - total_expense).round(2)
      if net.positive?
        percentage = total_income.zero? ? 0 : (net / total_income * 100).round(1)
        idx = add_node.call("surplus_node", "Surplus", net, percentage, "var(--color-success)")
        links << { source: cash_flow_idx, target: idx, value: net, color: "var(--color-success)", percentage: percentage }
      elsif net.negative?
        deficit = net.abs
        percentage = capacity.zero? ? 0 : (deficit / capacity * 100).round(1)
        idx = add_node.call("deficit_node", t("pages.dashboard.cashflow_preview.node_labels.deficit"), deficit, percentage, "var(--color-destructive)")
        links << { source: idx, target: cash_flow_idx, value: deficit, color: "var(--color-destructive)", percentage: percentage }
      end

      { nodes: nodes, links: links, currency_symbol: Money::Currency.new(currency).symbol }
    end

    # Nets subcategory expense and income totals, grouped by parent_id.
    # Returns { parent_id => [ { category:, total: net_amount }, ... ] }
    # Only includes subcategories with positive net (same direction as parent).
    def build_net_subcategories(expense_totals, income_totals)
      expense_subs = expense_totals.category_totals
        .select { |ct| ct.category.parent_id.present? }
        .index_by { |ct| ct.category.id }

      income_subs = income_totals.category_totals
        .select { |ct| ct.category.parent_id.present? }
        .index_by { |ct| ct.category.id }

      all_sub_ids = (expense_subs.keys + income_subs.keys).uniq
      result = {}

      all_sub_ids.each do |sub_id|
        exp_ct = expense_subs[sub_id]
        inc_ct = income_subs[sub_id]
        exp_total = exp_ct&.total || 0
        inc_total = inc_ct&.total || 0
        net = exp_total - inc_total
        category = exp_ct&.category || inc_ct&.category

        next if net.zero?

        parent_id = category.parent_id
        result[parent_id] ||= []
        result[parent_id] << { category: category, total: net.abs, net_direction: net > 0 ? :expense : :income }
      end

      result
    end

    # Builds sankey nodes/links for net categories with subcategory hierarchy.
    # Subcategories matching the parent's flow direction are shown as children.
    # Subcategories with opposite net direction appear on the OTHER side of the
    # sankey (handled when the other side calls this method).
    #
    # flow_direction: :inbound  (subcategory -> parent -> cash_flow) for income
    #                 :outbound (cash_flow -> parent -> subcategory) for expenses
    def process_net_category_nodes(categories:, total:, prefix:, net_subcategories_by_parent:, add_node:, links:, cash_flow_idx:, flow_direction:)
      matching_direction = flow_direction == :inbound ? :income : :expense

      categories.each do |ct|
        val = ct.total.to_f.round(2)
        next if val.zero?

        percentage = total.zero? ? 0 : (val / total * 100).round(1)
        color = ct.category.color.presence || Category::UNCATEGORIZED_COLOR
        node_key = "#{prefix}_#{ct.category.id || ct.category.name}"

        all_subs = ct.category.id ? (net_subcategories_by_parent[ct.category.id] || []) : []
        same_side_subs = all_subs.select { |s| s[:net_direction] == matching_direction }

        # Also check if any subcategory has opposite direction — those will be
        # rendered by the OTHER side's call to this method, linked to cash_flow
        # directly (they appear as independent nodes on the opposite side).
        opposite_subs = all_subs.select { |s| s[:net_direction] != matching_direction }

        if same_side_subs.any?
          parent_idx = add_node.call(node_key, ct.category.name, val, percentage, color, ct.category.filter_value)

          if flow_direction == :inbound
            links << { source: parent_idx, target: cash_flow_idx, value: val, color: color, percentage: percentage }
          else
            links << { source: cash_flow_idx, target: parent_idx, value: val, color: color, percentage: percentage }
          end

          same_side_subs.each do |sub|
            sub_val = sub[:total].to_f.round(2)
            sub_pct = val.zero? ? 0 : (sub_val / val * 100).round(1)
            sub_color = sub[:category].color.presence || color
            sub_key = "#{prefix}_sub_#{sub[:category].id}"
            sub_idx = add_node.call(sub_key, sub[:category].name, sub_val, sub_pct, sub_color, sub[:category].filter_value)

            if flow_direction == :inbound
              links << { source: sub_idx, target: parent_idx, value: sub_val, color: sub_color, percentage: sub_pct }
            else
              links << { source: parent_idx, target: sub_idx, value: sub_val, color: sub_color, percentage: sub_pct }
            end
          end
        else
          idx = add_node.call(node_key, ct.category.name, val, percentage, color, ct.category.filter_value)

          if flow_direction == :inbound
            links << { source: idx, target: cash_flow_idx, value: val, color: color, percentage: percentage }
          else
            links << { source: cash_flow_idx, target: idx, value: val, color: color, percentage: percentage }
          end
        end

        # Render opposite-direction subcategories as standalone nodes on this side,
        # linked directly to cash_flow. They represent subcategory surplus/deficit
        # that goes against the parent's overall direction.
        opposite_prefix = flow_direction == :inbound ? "expense" : "income"
        opposite_subs.each do |sub|
          sub_val = sub[:total].to_f.round(2)
          sub_pct = total.zero? ? 0 : (sub_val / total * 100).round(1)
          sub_color = sub[:category].color.presence || color
          sub_key = "#{opposite_prefix}_sub_#{sub[:category].id}"
          sub_idx = add_node.call(sub_key, sub[:category].name, sub_val, sub_pct, sub_color, sub[:category].filter_value)

          # Opposite direction: if parent is outbound (expense), this sub is inbound (income)
          if flow_direction == :inbound
            links << { source: cash_flow_idx, target: sub_idx, value: sub_val, color: sub_color, percentage: sub_pct }
          else
            links << { source: sub_idx, target: cash_flow_idx, value: sub_val, color: sub_color, percentage: sub_pct }
          end
        end
      end
    end

    def build_outflows_donut_data(net_totals)
      currency_symbol = Money::Currency.new(net_totals.currency).symbol
      total = net_totals.total_net_expense

      categories = net_totals.net_expense_categories
        .reject { |ct| ct.total.zero? }
        .sort_by { |ct| -ct.total }
        .map do |ct|
          {
            id: ct.category.id,
            name: ct.category.name,
            filter_value: ct.category.filter_value,
            amount: ct.total.to_f.round(2),
            currency: ct.currency,
            percentage: ct.weight.round(1),
            color: ct.category.color.presence || Category::UNCATEGORIZED_COLOR,
            icon: ct.category.lucide_icon
          }
        end

      { categories: categories, total: total.to_f.round(2), currency: net_totals.currency, currency_symbol: currency_symbol }
    end
end
