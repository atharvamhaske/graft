module.exports = {
  content: [__dirname + '/public/*.{html,js}'],
  future: { hoverOnlyWhenSupported: true },
  theme: {
    extend: {
      fontFamily: {
        sans: ['Geist', 'system-ui', 'sans-serif'],
        display: ['Graftserif', 'Georgia', 'serif'],
        pixel: ['Graftpixel', 'monospace'],
        mono: ['Graftmono', 'monospace'],
      },
      colors: {
        ink: '#202023',
        muted: '#616168',
        line: '#e5e5e7',
        accent: '#4f46e5',
        canvas: '#fafafa',
      },
      boxShadow: {
        press:
          'inset 0 1px 0 #ffffff40, inset 0 -2px 2px #0003, 0 1px 2px #18181b22, 0 3px 6px #18181b14',
        lift: 'inset 0 1px 0 #ffffff88, inset 0 -2px 2px #00000008, 0 1px 2px #18181b10, 0 3px 6px #18181b08',
        panel: '0 16px 48px -24px #25234d26, 0 3px 7px #18181b05',
      },
      transitionTimingFunction: { snap: 'cubic-bezier(.23,1,.32,1)' },
    },
  },
}
