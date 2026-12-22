// 首帧前同步执行：读取 ello.prefs，设置暗色 class、语言与根字号，避免闪烁。
(function () {
  var theme = 'dark';
  var locale = 'zh-CN';
  var size = 14;
  try {
    var raw = JSON.parse(localStorage.getItem('ello.prefs') || 'null');
    if (
      raw &&
      (raw.version === 6 ||
        raw.version === 5 ||
        raw.version === 4 ||
        raw.version === 3) &&
      raw.state
    ) {
      if (
        raw.state.theme === 'light' ||
        raw.state.theme === 'dark' ||
        raw.state.theme === 'system'
      ) {
        theme = raw.state.theme;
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
  root.lang = locale;
  root.style.colorScheme = dark ? 'dark' : 'light';
  if (
    window.elloDesktop &&
    window.elloDesktop.isElectron &&
    typeof window.elloDesktop.setZoomFactor === 'function'
  ) {
    try {
      window.elloDesktop.setZoomFactor(size / 14);
      root.style.removeProperty('font-size');
    } catch (e) {
      root.style.fontSize = size + 'px';
    }
  } else {
    root.style.fontSize = size + 'px';
  }
})();
