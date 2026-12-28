module.exports = {
  content: [__dirname + '/public/index.html'],
  future: { hoverOnlyWhenSupported: true },
  theme: {
    extend: {
      fontFamily: { sans: ['Geist', 'system-ui', 'sans-serif'] },
      colors: { ink: '#202023', muted: '#616168', line: '#e5e5e7', accent: '#4f46e5', canvas: '#fafafa' },
      boxShadow: {
        press: 'inset 0 1px 0 #ffffff32, inset 0 -2px 2px #0002, 0 2px 3px #18181b18',
        panel: '0 16px 48px -24px #25234d26, 0 3px 7px #18181b05',
      },
      transitionTimingFunction: { snap: 'cubic-bezier(.23,1,.32,1)' },
    },
  },
}
