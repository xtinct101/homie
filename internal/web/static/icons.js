'use strict';

// One stroke weight and view box across the console, including icon-only controls.
const glyphs = {
  terminal: 'M4 5l7 7-7 7m9-1h7',
  chevron: 'M9 6l6 6-6 6',
  down: 'M6 9l6 6 6-6',
  paperclip: 'M21 11 11 21a6 6 0 0 1-8.5-8.5l10-10a4 4 0 0 1 5.7 5.7l-10 10a2 2 0 0 1-2.8-2.8l9-9',
  plus: 'M12 4v16M4 12h16',
  close: 'M6 6l12 12M18 6L6 18',
  history: 'M3 11a9 9 0 1 1 2 7M3 5v6h6m3-4v5l3 2',
  write: 'M13 5H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-7M17 3a2.8 2.8 0 0 1 4 4L12 16l-5 1 1-5Z',
  more: 'M5 12h.1M12 12h.1M19 12h.1',
  send: 'M12 20V4m-7 7 7-7 7 7',
  mic: 'M8 6a4 4 0 0 1 8 0v5a4 4 0 0 1-8 0ZM4 11a8 8 0 0 0 16 0m-8 8v3',
  voice: 'M3 10v4m4.5-9v14M12 2v20m4.5-15v10M21 9v6',
  stop: 'M6 6h12v12H6z',
  check: 'M4 12l5 5L20 6',
  refresh: 'M20 11a8 8 0 0 0-14-5L3 9m0-6v6h6M4 13a8 8 0 0 0 14 5l3-3m0 6v-6h-6',
  search: 'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6',
  box: 'M3 7l9-5 9 5v10l-9 5-9-5Zm0 0 9 5 9-5m-9 5v10M7.5 4.5l9 5',
  server: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h1m-1 10h1',
  bell: 'M4 17h16l-2-3V9a6 6 0 0 0-12 0v5ZM10 20q2 3 4 0',
  settings: 'M4 7h7m6 0h3M4 17h3m6 0h7M17 7a3 3 0 1 1-6 0 3 3 0 1 1 6 0ZM13 17a3 3 0 1 1-6 0 3 3 0 1 1 6 0Z',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 7v5l3 2',
  clear: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM8 12l3 3 5-6',
  info: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 11v5m0-9v.5',
  play: 'M6 4v16l13-8Z',
  logs: 'M4 5h16M4 12h16M4 19h10',
  back: 'M20 12H4m7-7-7 7 7 7',
};
function icon(name, size = 16) {
  const svg = svgEl('svg', {
    viewBox: '0 0 24 24',
    width: size,
    height: size,
    class: 'icon',
    'aria-hidden': 'true',
    fill: 'none',
    stroke: 'currentColor',
    'stroke-width': name === 'more' ? 3.5 : 1.8,
    'stroke-linecap': 'round',
    'stroke-linejoin': 'round',
  });
  svg.append(svgEl('path', { d: glyphs[name] }));
  return svg;
}
function iconButton(name, label, onclick) {
  return h(
    'button',
    { type: 'button', class: 'btn s ghost icon-button', 'aria-label': label, title: label, onclick },
    icon(name, 19)
  );
}
