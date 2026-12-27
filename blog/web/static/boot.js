// 在首屏绘制前恢复主题，避免闪烁。刻意保持极小（无依赖、无模块）。
(function () {
  try {
    var t = localStorage.getItem("theme");
    if (!t) t = window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    document.documentElement.dataset.theme = t;
    // 记住侧边栏滚动位置（后台用）
    if (sessionStorage.getItem("scroll")) {
      window.addEventListener("DOMContentLoaded", function () {
        window.scrollTo(0, +sessionStorage.getItem("scroll"));
      });
    }
  } catch (e) {}
})();
