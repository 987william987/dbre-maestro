import type { ReactNode } from 'react'
import { AuthProvider } from '@/shared/auth/AuthContext'
import { LanguageProvider } from '@/shared/i18n/LanguageContext'
import { ThemeProvider } from '@/shared/theme/ThemeContext'
import { ToastProvider } from '@/shared/ui/ToastContext'

export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <LanguageProvider>
      <ThemeProvider>
        <AuthProvider>
          <ToastProvider>{children}</ToastProvider>
        </AuthProvider>
      </ThemeProvider>
    </LanguageProvider>
  )
}
