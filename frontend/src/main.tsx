import { QueryClientProvider } from "@tanstack/react-query";
import { Settings } from "lucide-react";
import { StrictMode, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { Link, Redirect, Route, Router, Switch, useRoute } from "wouter";
import { type Label, queryClient, useMe, useSync } from "./api";
import { AccountPage } from "./account";
import { AccountsPage } from "./accounts";
import { CategorizePage } from "./categorize";
import { DashboardPage } from "./dashboard";
import { LabelsPage } from "./labels";
import { SettingsPage } from "./settings";
import { TransactionsPage } from "./transactions";
import "./style.css";

const root = document.documentElement;
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");

// The Rails pages store both, so the first paint already looks right.
root.dataset.theme = localStorage.theme ?? (systemDark.matches ? "dark" : "light");
root.classList.toggle("privacy-mode", localStorage.privacyMode === "true");

function useTheme(theme?: "light" | "dark" | "system") {
  useEffect(() => {
    if (!theme) return;
    const apply = () => {
      const shown = theme === "system" ? (systemDark.matches ? "dark" : "light") : theme;
      root.dataset.theme = shown;
      localStorage.theme = shown;
    };
    apply();
    systemDark.addEventListener("change", apply);
    return () => systemDark.removeEventListener("change", apply);
  }, [theme]);
}

const navLink = (active: boolean) =>
  `rounded-lg px-3 py-1.5 font-medium text-sm focus-ring ${active ? "bg-container shadow-border-xs" : "text-secondary hover:bg-surface-hover"}`;

function App() {
  const [inAccounts] = useRoute("/accounts/*?");
  const [inSettings] = useRoute("/settings/*?");
  const me = useMe();
  useTheme(me.data?.theme);
  // Asked on every page: it starts the daily sync, also when the app was left open since yesterday.
  useSync();

  return (
    <div className="mx-auto max-w-5xl px-4 pb-24">
      <header className="flex items-center gap-1 py-4">
        <nav aria-label="Main" className="flex gap-1">
          <Link href="/" className={navLink}>
            Dashboard
          </Link>
          <Link href="/transactions" className={navLink}>
            Transactions
          </Link>
          <Link href="/accounts" className={navLink(inAccounts)}>
            Accounts
          </Link>
        </nav>
        <a href="/" className="ml-auto hidden rounded-lg px-3 py-1.5 text-secondary text-sm hover:underline focus-ring sm:block">
          Full app
        </a>
        <Link
          href="/settings"
          aria-label="Settings"
          className={(active) => `rounded-lg p-2 focus-ring max-sm:ml-auto ${active || inSettings ? "bg-container shadow-border-xs" : "text-secondary hover:bg-surface-hover"}`}
        >
          <Settings className="size-4" aria-hidden />
        </Link>
      </header>
      <main>
        <Switch>
          <Route path="/" component={DashboardPage} />
          <Route path="/transactions" component={TransactionsPage} />
          <Route path="/categorize" component={CategorizePage} />
          {(["categories", "tags", "merchants"] satisfies Label[]).map((kind) => (
            <Route key={kind} path={`/${kind}`}>
              <LabelsPage kind={kind} />
            </Route>
          ))}
          <Route path="/settings/:section?">{({ section }) => <SettingsPage section={section} />}</Route>
          <Route path="/accounts" component={AccountsPage} />
          <Route path="/accounts/:id">{({ id }) => <AccountPage key={id} id={id} />}</Route>
          <Route>
            <Redirect to="/" replace />
          </Route>
        </Switch>
      </main>
    </div>
  );
}

createRoot(document.getElementById("root") as HTMLElement).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <Router base="/next">
        <App />
      </Router>
    </QueryClientProvider>
  </StrictMode>,
);
