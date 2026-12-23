// 首帧前同步执行：读取 ello.prefs，设置暗色 class、语言、Bot 底色微光与根字号，避免闪烁。
(function () {
  var theme = 'dark';
  var locale = 'zh-CN';
  var size = 14;
  var botHue = 260;
  var botChroma = 0;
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
      var bf = raw.state.botFloor;
      if (bf && typeof bf === 'object' && bf.enabled !== false) {
        if (typeof bf.hue === 'number' && isFinite(bf.hue)) {
          botHue = ((Math.round(bf.hue) % 360) + 360) % 360;
        }
        if (typeof bf.chroma === 'number' && isFinite(bf.chroma)) {
          botChroma = Math.min(1.3, Math.max(0, Math.round(bf.chroma * 100) / 100));
        }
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
  root.setAttribute('data-bot-floor', '');
  root.style.setProperty('--bot-hue', String(botHue));
  root.style.setProperty('--bot-chroma', String(botChroma));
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
