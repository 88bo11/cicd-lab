// 后台编辑器：实时预览、工具栏、自动草稿、粘贴/拖拽上传图片。只在编辑器页加载。
const $ = (s, r = document) => r.querySelector(s);
const content = $("#content");
if (content) {
  const preview = $("#preview");
  const meta = $("#preview-meta");
  const wc = $("#word-count");
  const form = $("#editor-form");
  const title = $("#title");
  const slug = $("#slug");
  const KEY = "draft:" + (location.pathname || "new");
  let slugTouched = !!slug.value;

  /* 实时预览：防抖 350ms，服务端渲染保证一致 */
  let timer;
  async function render() {
    const text = content.value;
    wc.textContent = text.length + " 字符";
    try {
      const res = await fetch("/admin/preview", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ content: text }),
      });
      const data = await res.json();
      preview.innerHTML = data.html || "<p class='dim'>开始写正文，右侧会出现预览。</p>";
      meta.textContent = data.minutes ? `${data.minutes} min · ${data.words} 字` : "";
    } catch {}
  }
  content.addEventListener("input", () => {
    clearTimeout(timer);
    timer = setTimeout(render, 350);
    localStorage.setItem(KEY, JSON.stringify({ t: Date.now(), title: title.value, content: content.value }));
  });

  /* 恢复未保存草稿 */
  try {
    const saved = JSON.parse(localStorage.getItem(KEY) || "null");
    if (saved && saved.content && !content.value.trim()) {
      if (confirm("发现上次未保存的草稿（" + new Date(saved.t).toLocaleString() + "），恢复吗？")) {
        title.value = saved.title || title.value;
        content.value = saved.content;
        render();
      }
    }
  } catch {}
  form?.addEventListener("submit", () => localStorage.removeItem(KEY));

  /* 标题 → slug 自动生成 */
  title.addEventListener("input", () => {
    if (slugTouched) return;
    slug.value = title.value
      .toLowerCase()
      .replace(/[^\w\s-]/g, "")
      .trim()
      .replace(/\s+/g, "-")
      .replace(/-+/g, "-")
      .replace(/^-|-$/g, "");
  });
  slug.addEventListener("input", () => (slugTouched = true));

  /* 工具栏：包裹 / 行前缀 / 块 */
  function wrap(before, after = before, placeholder = "") {
    const { selectionStart: s, selectionEnd: e, value } = content;
    const selected = value.slice(s, e) || placeholder;
    content.setRangeText(before + selected + after, s, e, "select");
    content.focus();
    content.dispatchEvent(new Event("input"));
  }
  function line(prefix) {
    const { selectionStart: s, selectionEnd: e, value } = content;
    const ls = value.lastIndexOf("\n", s - 1) + 1;
    const le = value.indexOf("\n", e);
    const end = le < 0 ? value.length : le;
    const block = value.slice(ls, end).split("\n").map((l) => prefix + l).join("\n");
    content.setRangeText(block, ls, end, "select");
    content.focus();
    content.dispatchEvent(new Event("input"));
  }
  function block(text) {
    const { selectionStart: s, selectionEnd: e, value } = content;
    const insert = "\n" + text + "\n";
    const cur = value.slice(s, e);
    content.setRangeText(insert.replace("\n\n", "\n" + cur + "\n"), s, e, "end");
    content.focus();
    content.dispatchEvent(new Event("input"));
  }
  $("#toolbar")?.addEventListener("click", (e) => {
    const b = e.target.closest("button[data-wrap],button[data-line],button[data-block]");
    if (!b) return;
    if (b.dataset.line) line(b.dataset.line);
    else if (b.dataset.block) block(b.dataset.block);
    else wrap(b.dataset.wrap, b.dataset.wrap === "[" ? "]()" : b.dataset.wrap, b.dataset.wrap === "[" ? "链接文字" : "文字");
  });

  /* 图片上传 */
  const upload = async (file) => {
    if (!file || !file.type.startsWith("image/")) return;
    const fd = new FormData();
    fd.append("file", file);
    const btn = $("#upload-btn");
    btn.textContent = "⌛ 上传中…";
    try {
      const res = await fetch("/admin/upload", { method: "POST", body: fd });
      const data = await res.json();
      if (data.error) throw new Error(data.error);
      const { selectionStart: s, selectionEnd: e } = content;
      content.setRangeText(`![${file.name.replace(/\.[^.]+$/, "")}](${data.url})`, s, e, "end");
      content.focus();
      content.dispatchEvent(new Event("input"));
    } catch (err) {
      alert("上传失败：" + err.message);
    } finally {
      btn.textContent = "🖼 图";
    }
  };
  $("#upload-btn")?.addEventListener("click", () => $("#upload-input").click());
  $("#upload-input")?.addEventListener("change", (e) => upload(e.target.files[0]));
  content.addEventListener("paste", (e) => {
    const item = [...(e.clipboardData?.items || [])].find((i) => i.type.startsWith("image/"));
    if (item) { e.preventDefault(); upload(item.getAsFile()); }
  });
  ["dragover", "drop"].forEach((ev) => content.addEventListener(ev, (e) => e.preventDefault()));
  content.addEventListener("drop", (e) => upload(e.dataTransfer.files[0]));

  /* Tab 键插入两个空格 */
  content.addEventListener("keydown", (e) => {
    if (e.key === "Tab") { e.preventDefault(); content.setRangeText("  ", content.selectionStart, content.selectionEnd, "end"); }
  });
}
