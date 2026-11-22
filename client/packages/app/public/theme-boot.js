// 首帧前同步执行：读取 ello.prefs，设置暗色 class 与根字号，避免闪烁与字号跳动。
(function () {
  var theme = 'system';
  var size = 14;
  try {
    var raw = JSON.parse(localStorage.getItem('ello.prefs') || 'null');
    if (raw && raw.version === 2 && raw.state) {
      if (raw.state.theme === 'light' || raw.state.theme === 'dark') theme = raw.state.theme;
      if (typeof raw.state.fontSize === 'number' && window.__TAURI_INTERNALS__) {
        size = Math.min(18, Math.max(12, Math.round(raw.state.fontSize)));
      }
    }
  } catch (e) {}
  var dark = theme === 'dark' || (theme === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  var root = document.documentElement;
  if (dark) root.classList.add('dark');
  root.style.colorScheme = dark ? 'dark' : 'light';
  root.style.fontSize = size + 'px';
})();
