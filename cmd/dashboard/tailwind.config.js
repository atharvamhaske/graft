module.exports = {
  content: ['./app/*.tsx'],
  future: { hoverOnlyWhenSupported: true },
  theme: {
    extend: {
      fontFamily: {
        sans: ['var(--font-geist-sans)', 'system-ui', 'sans-serif'],
        mono: ['var(--font-geist-mono)', 'monospace'],
      },
      colors: {
        canvas: '#f5f5f7',
        rail: '#ededf0',
        ink: '#18181b',
        muted: '#57575f',
        line: '#e2e2e5',
        accent: '#c2410c',
        paper: '#ffffff',
      },
      transitionTimingFunction: { snap: 'cubic-bezier(.2,.8,.2,1)' },
      keyframes: {
        enter: {
          from: { opacity: '0', transform: 'translateY(6px)' },
          to: { opacity: '1', transform: 'translateY(0)' },
        },
        reveal: { from: { clipPath: 'inset(0 100% 0 0)' }, to: { clipPath: 'inset(0 0 0 0)' } },
        dial: {
          from: { opacity: 0, transform: 'rotate(-110deg) scale(.94)' },
          to: { opacity: 1, transform: 'rotate(-90deg) scale(1)' },
        },
      },
      animation: {
        enter: 'enter 200ms cubic-bezier(.2,.8,.2,1) backwards',
        reveal: 'reveal 320ms cubic-bezier(.2,.7,.35,1) backwards',
        dial: 'dial 260ms cubic-bezier(.2,.8,.2,1) backwards',
      },
      boxShadow: { control: '0 1px 2px #18181b0a, inset 0 1px 0 #ffffff24' },
    },
  },
}
