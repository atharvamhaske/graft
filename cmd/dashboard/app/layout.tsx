import { GeistSans } from 'geist/font/sans'
import { GeistMono } from 'geist/font/mono'
import '../input.css'

export const metadata = {
  title: 'Graft · Migration console',
  icons: { icon: '/graft.svg' },
}

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" className={`${GeistSans.variable} ${GeistMono.variable}`}>
      <body className="bg-white font-sans text-[15px] leading-normal text-ink antialiased selection:bg-orange-100">
        {children}
      </body>
    </html>
  )
}
