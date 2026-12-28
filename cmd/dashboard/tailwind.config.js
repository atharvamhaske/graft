module.exports = {
  content: ['./app/*.tsx'],
  future: { hoverOnlyWhenSupported: true },
  theme: {
    extend: {
      fontFamily: { sans: ['Inter Variable', 'system-ui', 'sans-serif'] },
      colors: {
        canvas: '#fafafa',
        ink: '#18181b',
        muted: '#65656d',
        line: '#e6e6e9',
        accent: '#c2410c',
        paper: '#ffffff',
      },
      boxShadow: { control: '0 1px 2px #18181b0a, inset 0 1px 0 #ffffff24' },
    },
  },
}
