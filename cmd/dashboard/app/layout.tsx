import '@fontsource-variable/inter/index.css'
import '../input.css'

export const metadata = {
  title: 'Graft · Migration console',
  icons: { icon: '/graft.svg' },
}

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="bg-white font-sans text-[13px] tracking-[-.015em] text-ink antialiased selection:bg-orange-100">
        {children}
      </body>
    </html>
  )
}
