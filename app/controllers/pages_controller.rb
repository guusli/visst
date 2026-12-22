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
            locals: { sankey_data: dashboard_data.cashflow, period: @period },
            visible: @accounts.any?,
            collapsible: true
          }
        },
        "outflows_donut" => -> {
          outflows_data = dashboard_data.outflows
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

    def dashboard_data
      @dashboard_data ||= Dashboard.new(Current.family, period: @period)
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
end
