// Guided tour: highlights interface elements step by step (spotlight + tooltip).
// Elements are found by [data-tour="…"] or CSS selectors; missing ones are skipped.
import React, { useCallback, useEffect, useLayoutEffect, useState } from "react";

const ADMIN_STEPS = [
  { sel: '[data-tour="floors"]', title: "Этажи", text: "Переключение этажей здания. Локации каждого этажа — вкладками ниже." },
  { sel: '[data-tour="locations"]', title: "Локации", text: "Ваши локации — вкладки. Служебные разделы (Аварии, Журнал, Помощь…) — справа вверху, рядом с температурой улицы. Лишние можно убрать, недостающие вернуть в «Мой интерфейс» (нажмите на своё имя справа вверху)." },
  { sel: '[data-tour="favbar"]', title: "Избранное", text: "Самые нужные локации — одним нажатием с любой страницы. Отмечаются звёздочкой ★ в «Мой интерфейс»." },
  { sel: ".segments .seg-head", title: "Сегмент", text: "Карточка системы: освещение, отопление, шторы… Метка «управление / наблюдение» показывает, можно ли управлять из SCADA." },
  { sel: ".segments .node", title: "Прибор", text: "Круг — прибор. Зелёный — включён, серый — выключен, красный пунктир — нет связи. Нажмите — откроется карточка управления, расписание и события." },
  { sel: ".segments .seg-head .am", title: "Авто / Ручной", text: "«Ручной» — управляете вы. «Авто» — управляют сценарии и расписания; ручные команды в «Авто» блокируются. Буква А/Р на приборе — его режим." },
  { sel: ".segments .reg", title: "Сценарии", text: "Карточки автоматизации: текущая температура, уставка − / +, режим и что сейчас делает сценарий. «Настройки» у заголовка — пороги и задержки." },
  { sel: '[data-tour="alarms"]', title: "Аварии", text: "Счётчик неквитированных аварий. Красный мигающий — серьёзная или критическая. В разделе «Аварии» можно выбрать избранные аварии со всплывающим окном." },
  { sel: '[data-tour="street"]', title: "Температура улицы", text: "Датчик наружного воздуха (ОВЕН). По нему работают завеса и другие сценарии." },
  { sel: '[data-tour="me"]', title: "Мой интерфейс", text: "Ваши локации, избранное. Здесь же можно в любой момент вернуть локации, от которых вы отказались при первом входе." },
  { sel: '[data-tour="help"]', title: "Помощь", text: "Инструкции по всем разделам. Экскурсию можно пройти ещё раз оттуда же. Удачной работы!" },
];

const USER_STEPS = [
  { sel: '[data-tour="mine"]', title: "Мои приборы", text: "Здесь ваши приборы. Нажмите на прибор — откроется управление: ВКЛ / ВЫКЛ и ваше собственное название прибора." },
  { sel: '[data-tour="pick"]', title: "Выбор приборов", text: "Добавить или убрать приборы из вашего списка." },
  { sel: '[data-tour="me"]', title: "Мой интерфейс", text: "Те же настройки — по нажатию на ваше имя." },
  { sel: '[data-tour="help"]', title: "Помощь", text: "Короткая инструкция и повтор экскурсии. Удачной работы!" },
];

export default function Tour({ role, onDone }) {
  const steps = role === "user" ? USER_STEPS : ADMIN_STEPS;
  const [i, setI] = useState(0);
  const [rect, setRect] = useState(null);

  const find = useCallback((k) => {
    for (let j = k; j >= 0 && j < steps.length; j++) {
      const el = document.querySelector(steps[j].sel);
      if (el && el.getBoundingClientRect().width > 0) return [j, el];
    }
    return [steps.length, null];
  }, [steps]);

  const measure = useCallback(() => {
    const el = document.querySelector(steps[i]?.sel);
    if (!el) return setRect(null);
    const r = el.getBoundingClientRect();
    setRect({ x: r.left - 6, y: r.top - 6, w: r.width + 12, h: r.height + 12 });
  }, [i, steps]);

  // skip steps whose element is not on screen (e.g. no favorites yet)
  useLayoutEffect(() => {
    const [j, el] = find(i);
    if (j !== i) { if (j >= steps.length) onDone(); else setI(j); return; }
    el.scrollIntoView({ block: "center", behavior: "smooth" });
    const t = setTimeout(measure, 350);
    return () => clearTimeout(t);
  }, [i]);

  useEffect(() => {
    window.addEventListener("resize", measure);
    window.addEventListener("scroll", measure, true);
    const k = (e) => { if (e.key === "Escape") onDone(); if (e.key === "ArrowRight") next(); if (e.key === "ArrowLeft") back(); };
    window.addEventListener("keydown", k);
    return () => { window.removeEventListener("resize", measure); window.removeEventListener("scroll", measure, true); window.removeEventListener("keydown", k); };
  });

  const next = () => (i + 1 >= steps.length ? onDone() : setI(i + 1));
  const back = () => {
    for (let j = i - 1; j >= 0; j--) if (document.querySelector(steps[j].sel)) return setI(j);
  };
  const st = steps[i];
  if (!st) return null;

  // tooltip below the target, or above if there is no room
  const vw = window.innerWidth, vh = window.innerHeight;
  const tipW = Math.min(360, vw - 24);
  let tip = { left: vw / 2 - tipW / 2, top: vh / 2 - 90 };
  if (rect) {
    const below = rect.y + rect.h + 14;
    tip = { left: Math.max(12, Math.min(vw - tipW - 12, rect.x + rect.w / 2 - tipW / 2)),
      top: below + 190 < vh ? below : Math.max(12, rect.y - 200) };
  }
  const total = steps.length;

  return (
    <div className="tour" role="dialog" aria-label="Экскурсия по интерфейсу">
      <div className="tour-block" />
      {rect && <div className="tour-spot" style={{ left: rect.x, top: rect.y, width: rect.w, height: rect.h }} />}
      <div className="tour-tip" style={{ left: tip.left, top: tip.top, width: tipW }} key={i}>
        <div className="tour-step">Шаг {i + 1} из {total}</div>
        <h3>{st.title}</h3>
        <p>{st.text}</p>
        <div className="tour-dots">{steps.map((_, k) => <span key={k} className={k === i ? "on" : ""} />)}</div>
        <div className="row" style={{ justifyContent: "space-between" }}>
          <button className="ghost" onClick={onDone}>Пропустить экскурсию</button>
          <span className="row" style={{ gap: 6 }}>
            {i > 0 && <button onClick={back}>Назад</button>}
            <button className="primary" onClick={next}>{i + 1 >= total ? "Готово" : "Далее"}</button>
          </span>
        </div>
      </div>
    </div>
  );
}
