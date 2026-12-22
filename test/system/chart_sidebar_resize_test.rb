require "application_system_test_case"

# Opening or closing a sidebar animates its width, which resizes the charts
# beside it on every frame. Charts that redrew on each of those frames made the
# animation stutter; they now stretch their drawing during the animation and
# draw once, at the size the animation ends on (utils/settled_resize).
class ChartSidebarResizeTest < ApplicationSystemTestCase
  include EntriesTestHelper
  LINE_CHART = "#main [data-controller~='time-series-chart']".freeze
  SANKEY = "#main [data-sankey-chart-target='chart']".freeze

  setup do
    sign_in users(:family_admin)
    page.driver.browser.manage.window.resize_to(1100, 900)
    visit account_path(accounts(:depository))
    assert_selector "#{LINE_CHART} svg"
    wait_until_settled
  end

  teardown do
    page.execute_script("localStorage.clear()") rescue nil
  end

  test "a sidebar animation redraws the account chart at most once, at its final size" do
    assert_redrawn_once_at_final_size LINE_CHART
  end

  test "a sidebar animation redraws the Sankey at most once, at its final size" do
    visit_dashboard
    assert_redrawn_once_at_final_size SANKEY
  end

  test "the chart's dates keep their shape and their place at the edges while a sidebar animates" do
    assert_selector "#{LINE_CHART} svg .tick text", count: 2
    page.execute_script(<<~JS)
      window.__labels = [];
      window.__sample = () => {
        const element = document.querySelector("#{LINE_CHART}");
        const container = element.getBoundingClientRect();
        const svg = element.querySelector("svg");
        const [first, last] = Array.from(element.querySelectorAll("svg .tick text")).map((t) => t.getBoundingClientRect());
        // Only frames where the drawing fills its container.
        const painted = svg && Math.round(Number(svg.getAttribute("width"))) === Math.round(container.width);
        if (first && last && painted) window.__labels.push([Math.round(container.width), first.left - container.left, container.right - last.right, first.width, last.width]);
      };
      // The settled baseline, before the toggle.
      window.__sample();
    JS
    before = chart_width
    step_left_sidebar
    wait_until_settled(changed_from: before)
    page.execute_script("window.__sample()")

    samples = page.evaluate_script("window.__labels")
    widths = samples.map(&:first)
    assert_equal before, widths.first, "sampling began after the animation had started"
    assert_equal chart_width, widths.last, "sampling ended before the animation finished"
    assert widths.any? { |width| width != widths.first && width != widths.last }, "no sample fell inside the animation: #{widths.uniq.inspect}"

    spread = samples.transpose.drop(1).map { |values| (values.max - values.min).round(1) }
    puts "date labels (left gap, right gap, widths) spread: #{spread.inspect}"
    assert spread.all? { |value| value <= 2 }, "the dates moved or changed shape during the animation: #{spread.inspect}"
  end

  # A quick drag back and forth can bring a chart back to the size it was drawn
  # at before it settles; its drawing must not stay stretched to the last size.
  test "a chart resized and back before it settles fits its container again" do
    result = page.evaluate_async_script(<<~JS)
      const done = arguments[0];
      const element = document.querySelector("#{LINE_CHART}");
      const original = element.clientWidth;
      element.style.width = Math.round(original * 0.6) + "px";
      requestAnimationFrame(() => requestAnimationFrame(() => {
        element.style.width = "";
        requestAnimationFrame(() => requestAnimationFrame(() => {
          const svg = element.querySelector("svg");
          done({ container: element.clientWidth, svg: Number(svg.getAttribute("width")), original, stretched: svg.hasAttribute("preserveAspectRatio") });
        }));
      }));
    JS

    assert_equal result["original"], result["container"]
    assert_equal result["container"], result["svg"], "the chart's drawing stayed stretched to the intermediate size: #{result.inspect}"
    assert_not result["stretched"], "the chart is back at its drawn size but still marked as stretched (preserveAspectRatio)"
  end

  # Only a width transition that can resize the chart (a sidebar beside it)
  # holds its redraw back until it ends; one elsewhere on the page, or out of
  # the layout, must not.
  test "a width transition elsewhere on the page does not hold back a resized chart's redraw" do
    {
      "in a box of its own" => "const box = document.createElement('div'); box.append(bar); document.body.append(box);",
      "fixed, directly in the body" => "bar.style.position = 'fixed'; bar.style.top = '0'; document.body.append(bar);"
    }.each do |where, place|
      visit account_path(accounts(:depository))
      assert_selector "#{LINE_CHART} svg"
      wait_until_settled

      elapsed = page.evaluate_async_script(<<~JS)
        const done = arguments[0];
        const bar = document.createElement("div");
        bar.style.cssText = "width: 0; height: 1px; transition: width 3s linear";
        #{place}
        requestAnimationFrame(() => requestAnimationFrame(() => {
          bar.style.width = "200px";
          requestAnimationFrame(() => {
            const element = document.querySelector("#{LINE_CHART}");
            const started = performance.now();
            element.style.width = Math.round(element.clientWidth * 0.6) + "px";
            const check = () => {
              const svg = element.querySelector("svg");
              if (svg && Number(svg.getAttribute("width")) === element.clientWidth && !svg.hasAttribute("preserveAspectRatio")) done(performance.now() - started);
              else if (performance.now() - started > 3000) done(null);
              else requestAnimationFrame(check);
            };
            requestAnimationFrame(check);
          });
        }));
      JS

      assert elapsed, "the resized chart was never redrawn (transition #{where})"
      assert_operator elapsed, :<, 700, "the resized chart waited for an unrelated transition #{where} (#{elapsed.round} ms)"
    end
  end

  # A Turbo morph can replace a sidebar while it animates; its transition then
  # never reports an end, and must not hold back every later redraw.
  test "a sidebar removed mid-animation does not hold back a resized chart's redraw" do
    page.execute_script(%(if (!document.querySelector("[name='csrf-token']")) { const m = document.createElement("meta"); m.name = "csrf-token"; m.content = "test"; document.head.append(m) }))
    elapsed = page.evaluate_async_script(<<~JS)
      const done = arguments[0];
      document.querySelector("[data-action='app-layout#toggleLeftSidebar']").click();
      setTimeout(() => {
        document.querySelector("[data-app-layout-target='leftSidebar']").remove();
        setTimeout(() => {
          const element = document.querySelector("#{LINE_CHART}");
          const started = performance.now();
          element.style.width = Math.round(element.clientWidth * 0.6) + "px";
          const check = () => {
            const svg = element.querySelector("svg");
            if (svg && Number(svg.getAttribute("width")) === element.clientWidth && !svg.hasAttribute("preserveAspectRatio")) done(performance.now() - started);
            else if (performance.now() - started > 3000) done(null);
            else requestAnimationFrame(check);
          };
          requestAnimationFrame(check);
        }, 500);
      }, 80);
    JS

    assert elapsed, "the resized chart was never redrawn"
    assert_operator elapsed, :<, 700, "the resized chart waited for the removed sidebar's transition (#{elapsed.round} ms)"
  ensure
    page.execute_script("localStorage.clear()") rescue nil
  end

  # A Sankey's bars have a set width; stretched with the drawing they thickened
  # or thinned during the animation and snapped back at the end.
  test "a Sankey's bars keep their width while a sidebar animates" do
    visit_dashboard
    assert_selector "#{SANKEY} svg path[data-settled-resize-keep-width]"
    page.execute_script(<<~JS)
      window.__bars = []; window.__sampling = true;
      const afterPaint = (fn) => requestAnimationFrame(() => setTimeout(fn, 0));
      const sample = () => {
        const bar = document.querySelector("#{SANKEY} svg path[data-settled-resize-keep-width]");
        if (bar) window.__bars.push(Math.round(bar.getBoundingClientRect().width * 10) / 10);
        if (window.__sampling) afterPaint(sample);
      };
      sample();
    JS
    before = chart_width(SANKEY)
    toggle_left_sidebar
    wait_until_settled(SANKEY, changed_from: before)
    page.execute_script("window.__sampling = false")

    widths = page.evaluate_script("window.__bars")
    assert_operator widths.size, :>, 3, "too few frames sampled"
    assert_operator widths.max - widths.min, :<=, 1, "a Sankey bar changed width during the animation: #{widths.uniq.inspect}"
  ensure
    page.execute_script("localStorage.clear()") rescue nil
  end

  # Margins are fixed in pixels (a Sankey's 16px extent): stretched with the drawing, what sits at the edges drifted
  # away from or towards them and jumped back at the end.
  test "bars and labels keep their distance from the chart's edges, and links stay on their bars, while a sidebar animates" do
    visit_dashboard
    assert_selector "#{SANKEY} svg path[data-settled-resize-keep-width]"
    page.execute_script(<<~JS)
      window.__gaps = []; window.__sampling = true;
      const afterPaint = (fn) => requestAnimationFrame(() => setTimeout(fn, 0));
      const sample = () => {
        // The chart's drawing, not an icon's svg beside it.
        const sankeySvg = document.querySelector("#{SANKEY} svg path[data-settled-resize-keep-width]").ownerSVGElement;
        const bars = Array.from(sankeySvg.querySelectorAll("path[data-settled-resize-keep-width]")).map((b) => b.getBoundingClientRect());
        const box = sankeySvg.getBoundingClientRect();
        // The links leaving the leftmost bars start on their right edge, and
        // the label beside those bars keeps its distance from it. Picked as
        // drawn, then followed.
        const leftmost = Math.min(...bars.map((b) => b.left));
        const firstColumn = bars.filter((b) => Math.abs(b.left - leftmost) < 1);
        const columnRight = Math.max(...firstColumn.map((b) => b.right));
        if (!window.__followed || !window.__followed.svg.isConnected || window.__followed.svg !== sankeySvg) {
          window.__followed = {
            svg: sankeySvg,
            links: Array.from(sankeySvg.querySelectorAll("path.sankey-link")).filter((l) => Math.abs(l.getBoundingClientRect().left - columnRight) < 2),
            label: Array.from(sankeySvg.querySelectorAll("text")).find((t) => { const r = t.getBoundingClientRect(); return r.left > columnRight && r.left - columnRight < 20; }),
          };
        }
        const joined = window.__followed.links.map((l) => l.getBoundingClientRect());
        const beside = window.__followed.label?.getBoundingClientRect();
        window.__gaps.push([
          leftmost - box.left,
          box.right - Math.max(...bars.map((b) => b.right)),
          joined.length ? Math.max(...joined.map((l) => Math.abs(l.left - columnRight))) : null,
          beside ? beside.left - columnRight : null,
        ].map((v) => v === null ? null : Math.round(v)));
        if (window.__sampling) afterPaint(sample);
      };
      sample();
    JS
    before = chart_width(SANKEY)
    toggle_left_sidebar
    wait_until_settled(SANKEY, changed_from: before)
    page.execute_script("window.__sampling = false")

    gaps = page.evaluate_script("window.__gaps")
    assert_operator gaps.size, :>, 3, "too few frames sampled"
    names = [ "Sankey left bar", "Sankey right bar", "Sankey links' start (from their bar)", "Sankey label (from its bar)" ]
    assert gaps.all? { |frame| frame[2] && frame[3] }, "no link or label beside the Sankey's first column: #{gaps.first.inspect}"
    moved = gaps.transpose.each_with_index.filter_map do |values, i|
      values = values.compact
      "#{names[i]}: #{values.inspect}" if values.any? && values.max - values.min > 1
    end
    assert_empty moved, "moved against the chart's edges during the animation"
  ensure
    page.execute_script("localStorage.clear()") rescue nil
  end

  # The Sankey drops its subcategory column below 640px. Stretching a drawing
  # across that width would show the wrong columns until the animation ends
  # (a squeezed column, or one that pops in at the end): it redraws as the
  # width passes the threshold instead.
  test "a Sankey animated across the subcategory width shows the columns for its width on every frame" do
    family = users(:family_admin).family
    parent = family.categories.create!(name: "Sankey Shopping", color: "#123456")
    child = family.categories.create!(name: "Sankey Groceries", parent: parent)
    account = family.accounts.create!(name: "Sankey checking", currency: "USD", balance: 0, accountable: Depository.new)
    create_transaction(account: account, category: parent, amount: 100, date: Date.current - 2)
    create_transaction(account: account, category: child, amount: 50, date: Date.current - 2)
    page.driver.browser.manage.window.resize_to(1040, 900)
    visit root_path
    assert_selector "#{SANKEY} svg"
    page.execute_script(%(document.querySelector("#{SANKEY}").scrollIntoView({ block: "center" })))
    wait_until_settled(SANKEY)

    page.execute_script(<<~JS)
      window.__frames = [];
      const chart = document.querySelector("#{SANKEY}");
      window.__sample = () => {
        const svg = chart.querySelector("svg");
        const width = chart.clientWidth;
        const painted = svg && Math.round(Number(svg.getAttribute("width"))) === Math.round(width);
        // By datum: the subcategory's bar, whether or not its label fits.
        const sub = !!svg && Array.from(svg.querySelectorAll("g > path:not(.sankey-link)")).some((bar) => bar.__data__?.name === "Sankey Groceries");
        if (painted) window.__frames.push([width, sub]);
      };
    JS
    before = chart_width(SANKEY)
    step_left_sidebar
    wait_until_settled(SANKEY, changed_from: before)
    page.execute_script("window.__sample()")

    frames = page.evaluate_script("window.__frames")
    widths = frames.map(&:first)
    assert_operator widths.min, :<, 640, "the chart never went below the threshold: #{widths.uniq.inspect}"
    assert_operator widths.max, :>=, 640, "the chart never reached the threshold: #{widths.uniq.inspect}"
    # Frames from inside the animation, on both sides of the threshold: the
    # first and last frames alone would pass with a chart that only redrew
    # at the end.
    inside = widths.reject { |width| width == widths.min || width == widths.max }
    assert inside.any? { |width| width < 640 }, "no painted frame inside the animation below 640px: #{widths.uniq.inspect}"
    assert inside.any? { |width| width >= 640 }, "no painted frame inside the animation at 640px or more: #{widths.uniq.inspect}"
    wrong = frames.reject { |width, sub| (width >= 640) == sub }
    assert_empty wrong, "frames showing the wrong columns for their width (width, subcategory shown): #{wrong.uniq.inspect}"
  ensure
    page.execute_script("localStorage.clear()") rescue nil
  end

  # A width transition around a chart must redraw it at its end, not a settle
  # delay after the sidebar has stopped. The sidebar's layout classes animate
  # only its width, so this test sets the max-width transition it covers.
  test "a sidebar's max-width animation redraws the chart as it ends" do
    result = page.evaluate_async_script(<<~JS)
      const done = arguments[0];
      const chart = document.querySelector("#{LINE_CHART}");
      const sidebar = document.querySelector("[data-app-layout-target='leftSidebar']");
      let ended = null; let drawn = null;
      sidebar.addEventListener("transitionend", (event) => { if (event.propertyName === "max-width") ended ??= performance.now(); });
      new MutationObserver((mutations) => {
        if (ended !== null && drawn === null && mutations.some((m) => Array.from(m.addedNodes).some((n) => n.nodeName === "svg"))) drawn = performance.now();
      }).observe(chart, { childList: true, subtree: true });
      sidebar.style.transition = "max-width 300ms linear";
      sidebar.getBoundingClientRect();
      // 60px narrower than it is now, as an arrow key or a reset would.
      const width = Math.round(sidebar.getBoundingClientRect().width) - 60;
      document.querySelector("[data-controller~='sidebar-resize']").style.setProperty("--left-sidebar-width", `${width}px`);
      setTimeout(() => done({ ended, drawn }), 1200);
    JS

    assert result["ended"], "the sidebar's max-width never animated: #{result.inspect}"
    assert result["drawn"], "the chart was not redrawn after the animation: #{result.inspect}"
    assert_operator result["drawn"] - result["ended"], :<, 80, "the chart waited out the settle delay after the sidebar stopped: #{result.inspect}"
  end

  # A height change (a dialog sized to the window)
  # is drawn at once: a vertical stretch would distort the charts' fixed
  # margins and a Sankey's flow widths until the settle.
  test "a chart whose height changes is redrawn at that height at once" do
    result = page.evaluate_async_script(<<~JS)
      const done = arguments[0];
      const element = document.querySelector("#{LINE_CHART}");
      const height = element.clientHeight + 120;
      element.style.height = `${height}px`;
      requestAnimationFrame(() => requestAnimationFrame(() => {
        const svg = element.querySelector("svg");
        done({ height, container: element.clientHeight, svg: Number(svg.getAttribute("height")), viewBox: Number(svg.getAttribute("viewBox").split(/[ ,]+/)[3]), stretched: svg.hasAttribute("preserveAspectRatio") });
      }));
    JS

    assert_equal result["height"], result["container"], "the container didn't take the new height: #{result.inspect}"
    assert_equal result["container"], result["svg"], "not drawn at the new height: #{result.inspect}"
    assert_equal result["container"], result["viewBox"], "drawn at the old height and stretched: #{result.inspect}"
    assert_not result["stretched"], "the drawing is stretched: #{result.inspect}"
  end

  private
    def toggle_left_sidebar
      # The toggle saves the preference first; the test layout has no csrf meta tag.
      page.execute_script(%(if (!document.querySelector("[name='csrf-token']")) { const m = document.createElement("meta"); m.name = "csrf-token"; m.content = "test"; document.head.append(m) }))
      find("[data-action='app-layout#toggleLeftSidebar']").click
    end

    # Toggles the left sidebar and moves its width transition through its
    # duration in `steps`, calling window.__sample() after each step is
    # painted. Left to run on the clock, the 300ms transition could paint only
    # its first and last frames on a slow machine. The transition is paused as
    # it starts and finished after the last step, so the charts see its end.
    def step_left_sidebar(steps: 20)
      page.execute_script(<<~JS)
        window.__transition = null;
        document.addEventListener("transitionrun", function pause(event) {
          if (event.propertyName !== "width" || event.target.dataset.appLayoutTarget !== "leftSidebar") return;
          document.removeEventListener("transitionrun", pause);
          window.__transition = event.target.getAnimations().find((animation) => animation.transitionProperty === "width");
          window.__transition.pause();
        });
      JS
      toggle_left_sidebar
      page.evaluate_async_script(<<~JS, steps)
        const [steps, done] = arguments;
        // Resize observers run after requestAnimationFrame callbacks and before
        // the paint, so a task queued from one sees what the frame showed.
        const afterPaint = (fn) => requestAnimationFrame(() => setTimeout(fn, 0));
        const step = (i) => {
          const transition = window.__transition;
          if (i > steps) { transition.finish(); done(); return; }
          transition.currentTime = transition.effect.getComputedTiming().duration * i / steps;
          afterPaint(() => { window.__sample(); step(i + 1); });
        };
        const started = () => window.__transition ? step(0) : requestAnimationFrame(started);
        started();
      JS
    end

    def visit_dashboard
      visit root_path
      assert_selector "#{SANKEY} svg"
      wait_until_settled(SANKEY)
    end

    def assert_redrawn_once_at_final_size(chart)
      page.execute_script(<<~JS)
        window.__draws = 0;
        new MutationObserver((mutations) => mutations.forEach((m) => m.addedNodes.forEach((node) => {
          if (node.nodeName === "svg") window.__draws++;
        }))).observe(document.querySelector("#{chart}"), { childList: true, subtree: true });
      JS
      before = chart_width(chart)
      toggle_left_sidebar
      wait_until_settled(chart, changed_from: before)

      # One draw as the animation ends; a loaded machine can stall long enough
      # mid-animation to settle once early, so allow a second. Redrawing on
      # every frame was 6-7 draws.
      assert_includes 1..2, page.evaluate_script("window.__draws")
    end

    def chart_width(chart = LINE_CHART)
      page.evaluate_script(%(document.querySelector(#{chart.to_json}).clientWidth))
    end

    # Waits (bounded) until the chart is drawn at its container's
    # size, unstretched, and that size has held for two checks in a row (and,
    # with changed_from, differs from that width).
    def wait_until_settled(chart = LINE_CHART, changed_from: nil)
      last = nil
      page.document.synchronize(10) do
        state = page.evaluate_script(<<~JS)
          (() => {
            const element = document.querySelector(#{chart.to_json});
            const svg = element.querySelector("svg");
            const viewBox = svg?.hasAttribute("viewBox") ? Number(svg.getAttribute("viewBox").split(/[ ,]+/)[2]) : element.clientWidth;
            return { width: element.clientWidth, drawn: !!svg && Number(svg.getAttribute("width")) === element.clientWidth && viewBox === element.clientWidth && !svg.hasAttribute("preserveAspectRatio") };
          })()
        JS
        stable = last && last["width"] == state["width"]
        last = state
        settled = state["drawn"] && stable && (changed_from.nil? || state["width"] != changed_from)
        raise Capybara::ExpectationNotMet, "the chart has not settled: #{state.inspect}" unless settled
      end
    end
end
