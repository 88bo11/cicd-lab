// 前台交互：原生 JS，无依赖，约 300 行。
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const reduced = matchMedia("(prefers-reduced-motion: reduce)").matches;
const css = getComputedStyle(document.documentElement);

/* ---------- 1. 主题切换：圆形揭示 ---------- */
const toggle = $("#theme-toggle");
function setTheme(t, x, y) {
  const apply = () => {
    document.documentElement.dataset.theme = t;
    localStorage.setItem("theme", t);
    const meta = $('meta[name="theme-color"]');
    if (meta) meta.content = t === "dark" ? "#121212" : "#faf6f0";
  };
  if (!document.startViewTransition || reduced) return apply();
  const r = x == null ? { right: innerWidth - 40, top: 30 } : { right: innerWidth - x, top: y };
  const rad = Math.hypot(Math.max(r.right, innerWidth - r.right), Math.max(r.top, innerHeight - r.top));
  document.documentElement.style.setProperty("--tx", x == null ? "calc(100% - 40px)" : x + "px");
  document.documentElement.style.setProperty("--ty", y == null ? "30px" : y + "px");
  document.documentElement.style.setProperty("--tr", rad + "px");
  document.documentElement.classList.add("theme-anim");
  const vt = document.startViewTransition(apply);
  vt.finished.finally(() => document.documentElement.classList.remove("theme-anim"));
}
toggle?.addEventListener("click", (e) => {
  const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
  setTheme(next, e.clientX, e.clientY);
});

/* ---------- 2. 导航文字乱码动效 ---------- */
const CHARS = "!<>-_\\/[]{}—=+*^?#________";
$$("[data-scramble]").forEach((el) => {
  const original = el.textContent;
  let frame, req;
  const run = () => {
    let iter = 0;
    clearInterval(frame);
    frame = setInterval(() => {
      el.textContent = original
        .split("")
        .map((ch, i) => (i < iter ? ch : CHARS[(Math.random() * CHARS.length) | 0]))
        .join("");
      iter += 1 / 2;
      if (iter >= original.length + 1) {
        el.textContent = original;
        clearInterval(frame);
      }
    }, 28);
  };
  if (!reduced) el.addEventListener("pointerenter", run);
});

/* ---------- 2b. 首页横幅：站长活动热力格（GitHub 风格） ----------
 * 10×10 = 最近 100 天，一天一格；深浅来自真实活动（登录 / 建 / 改 / 删文章），
 * 数据由 /api/heatmap 提供。左上角是起始日期、右下角是最后一天，当天一格标绿。
 * 无 JS 时是一幅普通的 "#" 点阵 HELLO。 */
const banner = $(".banner[data-banner]");
if (banner) {
  banner.classList.add("heat");
  banner.setAttribute("aria-label", "站长最近 100 天的活动热力格");
  banner.textContent = "";
  const cells = [];
  const frag = document.createDocumentFragment();
  for (let i = 0; i < 100; i++) {
    const s = document.createElement("span");
    s.className = "hv h0";
    s.style.setProperty("--d", ((i % 10) * 40 + Math.round(Math.random() * 120)) + "ms");
    frag.appendChild(s);
    cells.push(s);
  }
  banner.appendChild(frag);
  const start = document.createElement("span");
  start.className = "heat-label heat-start";
  const end = document.createElement("span");
  end.className = "heat-label heat-end";
  banner.append(start, end);
  fetch("/api/heatmap").then((r) => r.json()).then((d) => {
    (d.days || []).forEach((day, i) => {
      const cell = cells[i];
      if (!cell) return;
      const n = day.n || 0;
      cell.className = "hv " + (n >= 4 ? "h4" : n === 3 ? "h3" : n === 2 ? "h2" : n === 1 ? "h1" : "h0");
      cell.title = day.date + " · " + n + " 次";
      if (day.date === d.today) cell.classList.add("today");
    });
    const arr = d.days || [];
    start.textContent = arr[0]?.date || "";
    end.textContent = arr[arr.length - 1]?.date || "";
  }).catch(() => { /* 拿不到数据就保持空格 */ });
}

/* ---------- 3. 滚动显现 ---------- */
const io = "IntersectionObserver" in window;
document.documentElement.classList.toggle("no-io", !io);
if (io) {
  const obs = new IntersectionObserver(
    (entries) => entries.forEach((e) => e.isIntersecting && e.target.classList.add("in")),
    { rootMargin: "0px 0px -8% 0px", threshold: 0.05 }
  );
  $$(".reveal").forEach((el, i) => {
    el.style.transitionDelay = Math.min(i % 6, 4) * 60 + "ms";
    obs.observe(el);
  });
}

/* ---------- 4. 首页暖色余烬粒子 ---------- */
const canvas = $("#embers");
if (canvas && !reduced) {
  const ctx = canvas.getContext("2d");
  let w, h, dpr, parts = [], raf = 0, visible = true;
  const resize = () => {
    dpr = Math.min(devicePixelRatio || 1, 2);
    w = canvas.clientWidth; h = canvas.clientHeight;
    canvas.width = w * dpr; canvas.height = h * dpr;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    const n = Math.min(48, Math.floor((w * h) / 18000));
    parts = Array.from({ length: n }, spawn);
  };
  const spawn = () => ({
    x: Math.random() * w, y: h * (0.3 + Math.random() * 0.7), r: 0.8 + Math.random() * 2.4,
    vy: 0.15 + Math.random() * 0.45, vx: (Math.random() - 0.5) * 0.25, a: 0.15 + Math.random() * 0.5,
    ph: Math.random() * Math.PI * 2,
    hue: +css.getPropertyValue("--ember-h") || 24, sat: css.getPropertyValue("--ember-s").trim() || "75%",
    li: css.getPropertyValue("--ember-l").trim() || "60%",
  });
  const tick = (t) => {
    ctx.clearRect(0, 0, w, h);
    for (let i = 0; i < parts.length; i++) {
      const p = parts[i];
      p.y -= p.vy; p.x += p.vx + Math.sin(t / 1400 + p.ph) * 0.18;
      if (p.y < -10 || p.x < -10 || p.x > w + 10) parts[i] = spawn();
      const flicker = 0.75 + 0.25 * Math.sin(t / 500 + p.ph);
      ctx.beginPath();
      ctx.fillStyle = `hsla(${p.hue}, ${p.sat}, ${p.li}, ${p.a * flicker})`;
      ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2);
      ctx.fill();
    }
    raf = visible && !document.hidden ? requestAnimationFrame(tick) : 0;
  };
  const start = () => { if (!raf) raf = requestAnimationFrame(tick); };
  new IntersectionObserver(([e]) => { visible = e.isIntersecting; if (visible) start(); }).observe(canvas);
  document.addEventListener("visibilitychange", () => { if (!document.hidden && visible) start(); });
  addEventListener("resize", resize);
  resize(); start();
}

/* ---------- 4b. 终端里的双纽线（∞）：亮段沿曲线循环巡游 ----------
 * 伯努利双纽线参数方程逐点采样到字符网格，曲线本体是暗色字符，
 * 一段约 20% 的亮字符（主色）沿参数方向游动，像光点绕 ∞ 跑。 */
const inf = document.querySelector(".hero-art .ascii.big");
if (inf) {
  const COLS = 41, ROWS = 9;
  const DIM = "·:-", GLOW = "SXt8o%@&*+=";
  const rnd = (pool) => pool[(Math.random() * pool.length) | 0];
  const curve = []; // 沿双纽线采样的格子（去重相邻重复）
  let pr = -1, pc = -1;
  for (let i = 0; i < 460; i++) {
    const t = (i / 460) * Math.PI * 2, d = 1 + Math.sin(t) ** 2;
    const c = Math.round(((Math.cos(t) / d) + 1) / 2 * (COLS - 1));
    const r = Math.round(ROWS / 2 + ((Math.sin(t) * Math.cos(t)) / d) * (COLS - 1) * 0.24);
    if (r !== pr || c !== pc) { curve.push([r, c]); pr = r; pc = c; }
  }
  const N = curve.length;
  const base = new Map(curve.map(([r, c]) => [r + "," + c, rnd(DIM)])); // 曲线底色字符（固定）
  const render = (head, segLen, allBright) => {
    const glow = new Map();
    for (let i = 0; i < segLen; i++) {
      const [r, c] = curve[(head + i) % N];
      glow.set(r + "," + c, rnd(GLOW));
    }
    let html = "";
    for (let r = 0; r < ROWS; r++) {
      let line = "";
      for (let c = 0; c < COLS; c++) {
        const key = r + "," + c;
        if (glow.has(key)) line += `<span class="inf-hl">${glow.get(key)}</span>`;
        else if (base.has(key)) line += allBright ? `<span class="inf-hl">${base.get(key)}</span>` : base.get(key);
        else line += " ";
      }
      html += line + "\n";
    }
    inf.innerHTML = html;
  };
  if (reduced) {
    render(0, N, true); // 减少动效：整条曲线静态亮起
  } else {
    let head = 0, seen = true;
    const tick = () => {
      if (!seen || document.hidden) return;
      head = (head + 3) % N;
      render(head, Math.floor(N * 0.2), false);
    };
    new IntersectionObserver(([e]) => { seen = e.isIntersecting; }).observe(inf);
    setInterval(tick, 90);
    tick();
  }
}

/* ---------- 5. 阅读进度 + 目录高亮 ---------- */
const prose = $("#prose"), progress = $("#progress"), tocLinks = $$(".toc a");
if (prose && progress) {
  const update = () => {
    const rect = prose.getBoundingClientRect();
    const total = prose.offsetHeight - innerHeight * 0.4;
    const done = Math.min(Math.max(-rect.top + innerHeight * 0.3, 0), Math.max(total, 1));
    progress.style.width = (done / Math.max(total, 1)) * 100 + "%";
  };
  addEventListener("scroll", update, { passive: true });
  update();
}
if (tocLinks.length && io) {
  const heads = tocLinks.map((a) => document.getElementById(decodeURIComponent(a.hash.slice(1)))).filter(Boolean);
  const setActive = (id) => tocLinks.forEach((a) => a.classList.toggle("active", decodeURIComponent(a.hash.slice(1)) === id));
  const obs = new IntersectionObserver(
    (entries) => entries.forEach((e) => e.isIntersecting && setActive(e.target.id)),
    { rootMargin: "-10% 0px -75% 0px" }
  );
  heads.forEach((h) => obs.observe(h));
}

/* ---------- 6. 代码块：语言标签 + 复制 ---------- */
$$(".prose pre").forEach((pre) => {
  const code = pre.querySelector("code");
  if (!code || pre.querySelector(".code-head")) return;
  const lang = [...code.classList].find((c) => c.startsWith("language-"))?.slice(9) || "";
  const head = document.createElement("div");
  head.className = "code-head";
  head.innerHTML = `<span>${lang || "code"}</span><button type="button" aria-label="复制代码">copy</button>`;
  pre.prepend(head);
  head.querySelector("button").addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    try {
      await navigator.clipboard.writeText(code.innerText);
      btn.textContent = "✓ copied"; setTimeout(() => (btn.textContent = "copy"), 1500);
    } catch { btn.textContent = "✗ 失败"; }
  });
});

/* ---------- 7. 表情反应 ---------- */
const reactions = $("#reactions");
reactions?.addEventListener("click", async (e) => {
  const btn = e.target.closest(".react");
  if (!btn) return;
  btn.disabled = true;
  try {
    const res = await fetch("/api/reactions", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ post_id: +reactions.dataset.post, emoji: btn.dataset.emoji }),
    });
    const data = await res.json();
    if (data.error) throw new Error(data.error);
    $$(".react", reactions).forEach((b) => {
      const n = (data.counts || []).find((c) => c.emoji === b.dataset.emoji)?.count || 0;
      b.classList.toggle("on", b === btn ? data.on : b.classList.contains("on"));
      b.querySelector(".rc").textContent = n || "";
    });
  } catch {
    toast("操作失败，刷新再试");
  } finally { btn.disabled = false; }
});

/* ---------- 8. 回复评论 ---------- */
$$(".reply").forEach((b) =>
  b.addEventListener("click", () => {
    const form = $(".comment-form");
    if (!form) return;
    form.querySelector('[name="parent"]').value = b.dataset.id;
    const ta = form.querySelector("textarea");
    ta.placeholder = `回复 ${b.dataset.name}：`;
    form.scrollIntoView({ behavior: reduced ? "auto" : "smooth", block: "center" });
    setTimeout(() => ta.focus({ preventScroll: true }), 300);
  })
);

/* ---------- 9. 命令面板（Ctrl/⌘+K）---------- */
const palette = $("#palette"), pq = $("#palette-q"), results = $("#palette-results");
let sel = -1, items = [];
const openPalette = () => { palette?.showModal(); pq.value = ""; results.innerHTML = ""; sel = -1; pq.focus(); };
$("#open-palette")?.addEventListener("click", openPalette);
addEventListener("keydown", (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") { e.preventDefault(); openPalette(); }
  if (palette?.open && e.key === "Escape") palette.close();
});
palette?.addEventListener("click", (e) => { if (e.target === palette) palette.close(); });
palette?.addEventListener("keydown", (e) => {
  if (!items.length) return;
  if (e.key === "ArrowDown") { sel = (sel + 1) % items.length; e.preventDefault(); }
  else if (e.key === "ArrowUp") { sel = (sel - 1 + items.length) % items.length; e.preventDefault(); }
  else if (e.key === "Enter" && sel >= 0) { location.href = items[sel].href; e.preventDefault(); }
  items.forEach((li, i) => li.classList.toggle("sel", i === sel));
});
let searchTimer;
pq?.addEventListener("input", () => {
  clearTimeout(searchTimer);
  const q = pq.value.trim();
  if (!q) { results.innerHTML = ""; items = []; return; }
  searchTimer = setTimeout(async () => {
    const res = await fetch("/api/search?q=" + encodeURIComponent(q));
    const data = await res.json();
    items = [];
    results.innerHTML = (data.results || []).map((r) => `<li><a href="/blog/${r.slug}"><span>${escapeHTML(r.title)}</span><span class="dim">${escapeHTML(r.summary).slice(0, 40)}…</span></a></li>`).join("") || `<li class="palette-empty mono">grep: 没有匹配的文章</li>`;
    items = $$("li", results).filter((li) => li.querySelector("a"));
    sel = -1;
  }, 120);
});
const escapeHTML = (s) => s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

/* ---------- 10. Toast 自动消失 ---------- */
const toastEl = $("#toast");
function toast(msg) { if (toastEl) { toastEl.textContent = msg; toastEl.classList.remove("hide"); clearTimeout(toast._t); toast._t = setTimeout(() => toastEl.classList.add("hide"), 3200); } }
if (toastEl && !toastEl.classList.contains("hide")) setTimeout(() => toastEl.classList.add("hide"), 3500);

/* ---------- 12. 危险操作二次确认 ---------- */
$$("form[data-confirm]").forEach((f) => f.addEventListener("submit", (e) => { if (!confirm(f.dataset.confirm)) e.preventDefault(); }));

/* ---------- 13. 点外部关闭下拉 ---------- */
$$("details.menu").forEach((d) => document.addEventListener("click", (e) => { if (!d.contains(e.target)) d.open = false; }));

/* ---------- 14. 外链新标签打开兜底 ---------- */
$$('.prose a[href^="http"]').forEach((a) => { if (!a.hostname.endsWith(location.hostname)) { a.target = "_blank"; a.rel = "noopener noreferrer nofollow"; } });

/* ---------- 15. 鼠标轨迹拖影 ----------
 * 光标每划过一段距离就沿途掉一个随机 ASCII 字符，飘一下就淡出。
 * 只在带鼠标的设备启用；同屏最多几十个，多了不再生成。 */
if (!reduced && matchMedia("(hover: hover) and (pointer: fine)").matches) {
  const T_GLYPHS = "01SXt8o%@&*+=#?:.·~";
  const T_LIMIT = 40;
  const tJit = (n) => (Math.random() - 0.5) * n; // ±n/2 的随机抖动
  let tx = -1, ty = -1, tAlive = 0;
  addEventListener("pointermove", (e) => {
    if (tx < 0) { tx = e.clientX; ty = e.clientY; return; }
    if (Math.hypot(e.clientX - tx, e.clientY - ty) < 22 || tAlive >= T_LIMIT) return;
    tx = e.clientX; ty = e.clientY;
    const s = document.createElement("span");
    s.className = "m-trail" + (Math.random() < 0.12 ? " hot" : "");
    s.textContent = T_GLYPHS[(Math.random() * T_GLYPHS.length) | 0];
    s.style.left = e.clientX + tJit(8) + "px";
    s.style.top = e.clientY + tJit(8) + "px";
    document.body.appendChild(s);
    tAlive++;
    s.addEventListener("animationend", () => { s.remove(); tAlive--; });
  }, { passive: true });
}
