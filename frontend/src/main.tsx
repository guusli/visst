import { QueryClientProvider } from "@tanstack/react-query";
import { ArrowDownUp, House, Settings, Wallet } from "lucide-react";
import { StrictMode, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { Link, Redirect, Route, Router, Switch, useRoute } from "wouter";
import { queryClient, useMe, useSync } from "./api";
import { AccountPage } from "./account";
import { AccountsPage } from "./accounts";
import { CategorizePage } from "./categorize";
import { DashboardPage } from "./dashboard";
import { isPrivacyMode, setPrivacyMode } from "./privacy-mode";
import { SettingsPage } from "./settings";
import { JoinPage, SignInPage } from "./sign-in";
import { TransactionsPage } from "./transactions";
import "./style.css";

const root = document.documentElement;
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");

// Before the first paint, which the settings from the server would come too late for.
root.dataset.theme = localStorage.theme ?? (systemDark.matches ? "dark" : "light");
setPrivacyMode(isPrivacyMode());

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

const PAGES = [
  { href: "/", label: "Dashboard", Icon: House },
  { href: "/transactions", label: "Transactions", Icon: ArrowDownUp },
  { href: "/accounts", label: "Accounts", Icon: Wallet },
  { href: "/settings", label: "Settings", Icon: Settings },
];

// A phone shows only the icons, and the current page's name.
function NavLink({ href, label, Icon }: (typeof PAGES)[number]) {
  const [exact] = useRoute(href);
  const [below] = useRoute(`${href}/*?`);
  const active = exact || (href !== "/" && below);

  return (
    <Link
      href={href}
      aria-current={active ? "page" : undefined}
      className={`flex h-12 items-center gap-2 rounded-full font-medium text-sm focus-ring sm:h-10 sm:px-4 ${
        active ? "bg-selected px-5" : "w-12 justify-center text-secondary hover:bg-surface-hover sm:w-auto"
      }`}
    >
      <Icon className="size-5 shrink-0 sm:size-4" aria-hidden />
      <span className={active ? "" : "max-sm:sr-only"}>{label}</span>
    </Link>
  );
}

function App() {
  const me = useMe();
  useTheme(me.data?.theme);
  // Asked on every page: it starts the daily sync, also when the app was left open since yesterday.
  useSync();

  return (
    <div className="mx-auto max-w-5xl px-4 pb-28">
      <header className="flex items-center justify-between py-4">
        <nav
          aria-label="Main"
          className="z-20 flex gap-1 rounded-full bg-container p-1.5 max-sm:fixed max-sm:bottom-[max(1rem,env(safe-area-inset-bottom))] max-sm:left-1/2 max-sm:-translate-x-1/2 max-sm:shadow-border-lg"
        >
          {PAGES.map((page) => (
            <NavLink key={page.href} {...page} />
          ))}
        </nav>
      </header>
      <main>
        <Switch>
          <Route path="/" component={DashboardPage} />
          <Route path="/transactions" component={TransactionsPage} />
          <Route path="/categorize" component={CategorizePage} />
          {["categories", "tags", "merchants"].map((kind) => (
            <Route key={kind} path={`/${kind}`}>
              <Redirect to={`/settings/${kind}`} replace />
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
      <Router>
        <Switch>
          <Route path="/sign-in" component={SignInPage} />
          <Route path="/join/:token">{({ token }) => <JoinPage token={token} />}</Route>
          <Route>
            <App />
          </Route>
        </Switch>
      </Router>
    </QueryClientProvider>
  </StrictMode>,
);
