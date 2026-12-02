// 首帧前同步执行：读取 ello.prefs，设置暗色 class、强调色、语言与根字号，避免闪烁。
(function () {
  var theme = 'dark';
  var accent = 'indigo';
  var locale = 'zh-CN';
  var size = 14;
  try {
    var raw = JSON.parse(localStorage.getItem('ello.prefs') || 'null');
    if (raw && raw.version === 3 && raw.state) {
      if (
        raw.state.theme === 'light' ||
        raw.state.theme === 'dark' ||
        raw.state.theme === 'system'
      ) {
        theme = raw.state.theme;
      }
      if (
        raw.state.accent === 'indigo' ||
        raw.state.accent === 'cerulean' ||
        raw.state.accent === 'jade' ||
        raw.state.accent === 'iris'
      ) {
        accent = raw.state.accent;
      }
      if (raw.state.locale === 'zh-CN' || raw.state.locale === 'en') {
        locale = raw.state.locale;
      }
      if (
        typeof raw.state.fontSize === 'number' &&
        window.elloDesktop &&
        window.elloDesktop.isElectron
      ) {
        size = Math.min(18, Math.max(12, Math.round(raw.state.fontSize)));
      }
    }
  } catch (e) {}
  var dark =
    theme === 'dark' ||
    (theme === 'system' &&
      window.matchMedia('(prefers-color-scheme: dark)').matches);
  var root = document.documentElement;
  if (dark) root.classList.add('dark');
  else root.classList.remove('dark');
  root.dataset.accent = accent;
  root.lang = locale;
  root.style.colorScheme = dark ? 'dark' : 'light';
  root.style.fontSize = size + 'px';
})();
