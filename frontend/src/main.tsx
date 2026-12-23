import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { Link, Redirect, Route, Router, Switch, useRoute } from "wouter";
import { type Label, queryClient, useMe } from "./api";
import { AccountPage } from "./account";
import { AccountsPage } from "./accounts";
import { CategorizePage } from "./categorize";
import { DashboardPage } from "./dashboard";
import { LabelsPage } from "./labels";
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
      root.dataset.theme = theme === "system" ? (systemDark.matches ? "dark" : "light") : theme;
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
  const me = useMe();
  useTheme(me.data?.theme);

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
        <a href="/" className="ml-auto rounded-lg px-3 py-1.5 text-secondary text-sm hover:underline focus-ring">
          Full app
        </a>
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
