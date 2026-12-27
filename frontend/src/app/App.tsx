import { useEffect, useState, type ReactNode } from "react";
import { Link, Outlet, useLocation, useNavigationType } from "react-router-dom";
import {
  PieChartOutlined,
  AimOutlined,
  BankOutlined,
  FundOutlined,
  HomeOutlined,
  MoonOutlined,
  RedoOutlined,
  RiseOutlined,
  SettingOutlined,
  SunOutlined,
  TransactionOutlined,
  WalletOutlined,
} from "../components/ui/icons";
import { Button, Drawer } from "../components/ui";
import { togglePrivacy, usePrivacy } from "../presentation/privacy";
import { DisplayControlsContext } from "../components/layout/displayControls";
import { BuildFooter } from "./BuildFooter";
import { DemoNotice } from "./DemoNotice";
import { useTheme } from "./theme";
import julius from "../assets/julius.webp";
import { SkipLink } from "../components/SkipLink";
import { useCompactScreen } from "../components/shared/useCompactScreen";
import { useTranslation } from "../i18n/context";
import type { MessageKey } from "../i18n/messages";

const navItems: { path: string; name: MessageKey; icon: ReactNode }[] = [
  { path: "/", name: "todayView", icon: <HomeOutlined /> },
  { path: "/analise", name: "analysisView", icon: <PieChartOutlined /> },
  { path: "/transacoes", name: "transactions", icon: <TransactionOutlined /> },
  {
    path: "/contas-e-cartoes",
    name: "accounts",
    icon: <BankOutlined />,
  },
  { path: "/pendencias", name: "payables", icon: <WalletOutlined /> },
  { path: "/recorrencias", name: "recurrences", icon: <RedoOutlined /> },
  { path: "/investimentos", name: "investments", icon: <RiseOutlined /> },
  { path: "/metas", name: "goals", icon: <AimOutlined /> },
  {
    path: "/patrimonio",
    name: "netWorth",
    icon: <FundOutlined />,
  },
  { path: "/configuracoes", name: "settings", icon: <SettingOutlined /> },
];
export function App() {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const navigationType = useNavigationType();
  const hidden = usePrivacy();
  const compact = useCompactScreen();
  const [menuOpen, setMenuOpen] = useState(false);
  const [theme, setTheme] = useTheme();
  // pushState keeps the old scroll offset: a new page must open at its top.
  useEffect(() => {
    if (navigationType !== "POP") window.scrollTo?.(0, 0);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pathname]);
  const privacyLabel = t(hidden ? "showFigures" : "hideFigures");
  const controls = (
    <div className="display-controls">
      <Button onClick={togglePrivacy} aria-label={privacyLabel} title={privacyLabel} aria-pressed={hidden}>
        <svg
          aria-hidden="true"
          width="18"
          height="18"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
        >
          <path d="M2 12 Q12 -3 22 12 Q12 27 2 12Z" />
          <circle cx="12" cy="12" r="3" />
          {hidden && <path d="M3 3L21 21" />}
        </svg>
      </Button>
      <Button
        role="switch"
        aria-label={t("darkTheme")}
        title={t(theme === "dark" ? "lightTheme" : "darkTheme")}
        aria-checked={theme === "dark"}
        onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
      >
        {theme === "dark" ? <SunOutlined /> : <MoonOutlined />}
      </Button>
    </div>
  );
  const navigation = (
    <nav aria-label={t("navigation")}>
      <ul className="app-navigation">
        {navItems.map((item) => {
          const active =
            item.path === "/"
              ? pathname === "/" || pathname === "/hoje"
              : pathname === item.path || pathname.startsWith(`${item.path}/`);
          return (
            <li key={item.path}>
              {item.name === "accounts" && <span className="nav-heading">{t("organizeNav")}</span>}
              {item.name === "investments" && <span className="nav-heading">{t("planNav")}</span>}
              <Link to={item.path} aria-current={active ? "page" : undefined} onClick={() => setMenuOpen(false)}>
                {item.icon}
                <span>{t(item.name)}</span>
              </Link>
            </li>
          );
        })}
      </ul>
    </nav>
  );
  return (
    <div className="app-layout" data-private={hidden}>
      <SkipLink />
      <header className="app-header">
        {compact && (
          <Button
            type="text"
            aria-label={t("openNavigation")}
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen(true)}
          >
            ☰
          </Button>
        )}
        <Link to="/" className="app-brand">
          <img src={julius} alt="" />
          <span className="app-brand-text">
            <span className="app-brand-title">Julius</span>
            {!compact && <span className="app-brand-subtitle">{t("brandSubtitle")}</span>}
          </span>
        </Link>
        {compact && controls}
      </header>
      {compact ? (
        <Drawer open={menuOpen} onClose={() => setMenuOpen(false)} placement="left" width={280} title="Julius">
          {navigation}
        </Drawer>
      ) : (
        <aside className="app-sidebar">{navigation}</aside>
      )}
      <main className="app-main" id="conteudo-principal" tabIndex={-1}>
        <DemoNotice />
        <DisplayControlsContext.Provider value={compact ? null : controls}>
          <Outlet />
        </DisplayControlsContext.Provider>
        <BuildFooter />
      </main>
    </div>
  );
}
