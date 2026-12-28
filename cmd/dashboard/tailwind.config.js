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
        accent: '#4f46e5',
        paper: '#ffffff',
      },
      transitionTimingFunction: { snap: 'cubic-bezier(.2,.8,.2,1)' },
      keyframes: {
        activity: { '0%,100%': { transform: 'scaleY(.4)' }, '45%': { transform: 'scaleY(1)' } },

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
        activity: 'activity 900ms ease-in-out infinite',
        enter: 'enter 200ms cubic-bezier(.2,.8,.2,1) backwards',
        reveal: 'reveal 320ms cubic-bezier(.2,.7,.35,1) backwards',
        dial: 'dial 260ms cubic-bezier(.2,.8,.2,1) backwards',
      },
      boxShadow: {
        primary: 'inset 0 1px 0 #ffffff40, inset 0 -1px 2px #312e813d, 0 2px 4px #312e8126',
        control: '0 1px 2px #18181b0a, inset 0 1px 0 #ffffff24',
      },
    },
  },
}
