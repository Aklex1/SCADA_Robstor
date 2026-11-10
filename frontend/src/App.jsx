import { DecorLayer, DecorToggle, SeasonIcon } from "./components/Decor.jsx";
import React, { useEffect, useMemo, useState } from "react";
import { can, useStore, ROLE_RU } from "./store.jsx";
import { FavoritesBar, MyDevicesPage, MyInterfaceModal, visibleLocations } from "./components/MyInterface.jsx";
import LocationView from "./components/LocationView.jsx";
import { AlarmsPage, JournalPage, RuntimePage, UsersPage } from "./pages/Pages.jsx";
import { ChangePasswordScreen, IdleLogout, LoginPage, useTabletExit } from "./components/Auth.jsx";
import SettingsPage from "./pages/Settings.jsx";
import DevicesPage from "./pages/Devices.jsx";
import ControllersPage from "./pages/Controllers.jsx";
import StructurePage from "./pages/Structure.jsx";
import { AutomationsPage } from "./components/Automations.jsx";
import Logo from "./components/Logo.jsx";
import Tour from "./components/Tour.jsx";
import AlarmPopup from "./components/AlarmPopup.jsx";
import VoiceButton from "./components/Voice.jsx"; // voice assistant + admin «Сводка 24 часа»
import HelpPage from "./pages/Help.jsx";


function useHashRoute() {
  const [h, setH] = useState(() => location.hash.slice(1));
  useEffect(() => {
    const f = () => setH(location.hash.slice(1));
    window.addEventListener("hashchange", f);
    return () => window.removeEventListener("hashchange", f);
  }, []);
  return [h, (v) => { location.hash = v; }];
}

function ThemeToggle() {
  const [theme, setTheme] = useState(() => document.documentElement.dataset.theme || "dark");
  const next = theme === "dark" ? "light" : "dark";
  return (
    <button className="ghost" title={next === "light" ? "Светлая тема" : "Тёмная тема"} aria-label="Тема"
      onClick={() => { document.documentElement.dataset.theme = next; try { localStorage.setItem("scada.theme", next); } catch {} setTheme(next); }}>
      {theme === "dark" ? "☀" : "☾"}
    </button>
  );
}

function Toasts() {
  const { toasts } = useStore();
  return <div className="toasts">{toasts.map((t) => <div key={t.id} className={"toast " + t.kind}>{t.text}</div>)}</div>;
}

// service pages available to a role (tabs in the top bar)
function servicePages(user) {
  if (!user || user.role === "tablet") return [];
  if (user.role === "user") return [["mine", "Мои приборы"], ["help", "Помощь"]];
  return [["alarms", "Аварии"], ["journal", "Журнал"], ["runtime", "Наработка"],
    ...(can(user, "admin") ? [["automation", "Автоматизация"], ["devices", "Устройства"], ["structure", "Структура"], ["controllers", "Контроллеры"], ["users", "Пользователи"], ["settings", "Настройки"]] : []),
    ["help", "Помощь"]];
}

export default function App() {
  const { user, plant, states, alarms, ws, logout, act } = useStore();
  const [route, go] = useHashRoute();
  const [myUI, setMyUI] = useState(false);
  const [tour, setTour] = useState(false);
  const tabletExit = useTabletExit();

  // floors with the locations this user chose to see (server already limits to the user's scope)
  const floors = useMemo(() => (plant?.floors || [])
    .map((f) => ({ ...f, locations: user ? visibleLocations(user, f) : f.locations }))
    .filter((f) => f.locations.length || can(user, "admin")), [plant, user]);
  const isUser = user?.role === "user";
  const [floorId, page] = useMemo(() => {
    const [f, p] = route.split("/");
    const fl = floors.find((x) => x.id === f) || floors[0];
    const favFirst = user?.prefs?.favorites?.[0];
    const def = isUser ? "mine" : (favFirst && fl?.locations.some((l) => l.id === favFirst) ? favFirst : fl?.locations[0]?.id);
    // a link left from another user / another role (e.g. "#16/users" on a wall tablet) falls back to the default page
    const ok = p && (fl?.locations.some((l) => l.id === p) || servicePages(user).some(([id]) => id === p));
    return [fl?.id, ok ? p : def];
  }, [route, floors, user, isUser]);

  if (!user) return <><LoginPage /><Toasts /></>;
  if (user.must_change_pw) return <><ChangePasswordScreen /><Toasts /></>;
  if (!plant) return <div className="stub">Загрузка…</div>;

  const isTablet = user.role === "tablet";
  const firstLogin = !user.prefs?.onboarded && user.role !== "admin" && !isTablet;
  // guided tour right after the first-login chooser (not for the system admin / viewer)
  const tourRoles = ["building_admin", "location_admin", "user"];
  const showTour = tour || (!firstLogin && !myUI && tourRoles.includes(user.role) && !user.prefs?.tour_done);
  const endTour = () => { setTour(false); if (!user.prefs?.tour_done) act.savePrefs({ ...user.prefs, tour_done: true }); };
  const floor = floors.find((f) => f.id === floorId);
  const loc = floor?.locations.find((l) => l.id === page);
  const street = states["_street"];
  const unacked = alarms.filter((a) => !a.acked_at);
  const hot = unacked.some((a) => a.severity === "critical" || a.severity === "major");
  const activeCritical = alarms.filter((a) => !a.cleared_at && a.severity === "critical");

  const service = servicePages(user);

  return (
    <div className={isTablet ? "tablet-mode" : undefined}>
      <header className="topbar">
        <div className="brand" {...tabletExit}><Logo size={34} /><span>ROBSTOR <span className="brand-sub">SCADA</span></span><span className="decor-inline brand-leaf"><SeasonIcon size={15} /></span>
          {isTablet && <span className="brand-sub">· {user.full_name || loc?.name}</span>}</div>
        <div className="floors" data-tour="floors" role="tablist" aria-label="Этаж" style={isUser || isTablet ? { display: "none" } : undefined}>
          {floors.map((f) => (
            <button key={f.id} className={f.id === floorId ? "active" : ""} onClick={() => go(`${f.id}/${f.locations[0]?.id || ""}`)}>{f.name}</button>
          ))}
        </div>
        <div className="spacer" />
        {!isTablet && (
          <nav className="svc" aria-label="Разделы">
            {service.map(([id, name]) => (
              <button key={id} data-tour={id === "help" ? "help" : undefined} className={id === page ? "active" : ""} onClick={() => go(`${floorId}/${id}`)}>
                {name}{id === "alarms" && unacked.length ? ` (${unacked.length})` : ""}
              </button>
            ))}
          </nav>
        )}
        <div className="street" data-tour="street" title="Температура наружного воздуха (ОВЕН, Modbus)">
          <span className="decor-inline"><SeasonIcon size={13} cold={street?.num != null && street.num <= 0} /></span>T улицы <b>{street?.num != null ? `${street.num > 0 ? "+" : ""}${Number(street.num).toFixed(1)}°` : "—"}</b>
        </div>
        <button data-tour="alarms" className={"alarm-btn " + (hot ? "hot" : unacked.length ? "warm" : "")} onClick={() => go(`${floorId}/alarms`)}>
          ⚠ {alarms.length}
        </button>
        <div className="conn" title={ws ? "Связь с сервером SCADA" : "Нет связи с сервером"}><span className={"dot" + (ws ? "" : " bad")} />{ws ? "online" : "offline"}</div>
        <DecorToggle />
        <ThemeToggle />
        {!isTablet && <>
          <button className="ghost user" data-tour="me" title="Мой интерфейс: локации, избранное, приборы" onClick={() => setMyUI(true)}>
            <b>{user.full_name || user.username}</b><span className="role"><br />{ROLE_RU[user.role]}</span>
          </button>
          <button className="ghost" onClick={logout} title="Выйти">⎋</button>
        </>}
      </header>

      {activeCritical.length > 0 && (
        <div className="alarm-strip">
          <span>🔴 КРИТИЧЕСКАЯ АВАРИЯ:</span>
          <span className="grow">{activeCritical[0].message}{activeCritical.length > 1 ? ` (+${activeCritical.length - 1})` : ""}</span>
          <button className="danger" onClick={() => go(`${floorId}/alarms`)}>Открыть</button>
        </div>
      )}

      <FavoritesBar go={go} current={page} />

      {!isUser && !isTablet && (
        <nav className="nav" data-tour="locations">
          {floor?.locations.map((l) => (
            <button key={l.id} className={l.id === page ? "active" : ""} onClick={() => go(`${floorId}/${l.id}`)}>{l.name}</button>
          ))}
        </nav>
      )}

      <main>
        {loc && <LocationView key={loc.id} location={loc} />}
        {page === "mine" && <MyDevicesPage onEdit={() => setMyUI(true)} />}
        {!isUser && !isTablet && page === "alarms" && <AlarmsPage />}
        {page === "journal" && !isTablet && <JournalPage />}
        {page === "runtime" && !isTablet && <RuntimePage />}
        {page === "users" && can(user, "admin") && <UsersPage />}
        {page === "settings" && can(user, "admin") && <SettingsPage />}
        {page === "devices" && can(user, "admin") && <DevicesPage />}
        {page === "automation" && can(user, "admin") && <AutomationsPage />}
        {page === "controllers" && can(user, "admin") && <ControllersPage />}
        {page === "structure" && can(user, "admin") && <StructurePage />}
        {page === "help" && !isTablet && <HelpPage onTour={user.role === "viewer" ? null : () => { go(`${floorId}/${isUser ? "mine" : floor?.locations[0]?.id || ""}`); setTimeout(() => setTour(true), 300); }} />}
      </main>
      {(firstLogin || myUI) && <MyInterfaceModal first={firstLogin} onClose={() => setMyUI(false)} />}
      {showTour && !firstLogin && <Tour role={user.role} onDone={endTour} />}
      <DecorLayer still={isTablet} />
      <AlarmPopup />
      <VoiceButton />
      <IdleLogout />
      <Toasts />
    </div>
  );
}
