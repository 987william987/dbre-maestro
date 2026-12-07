import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'

/**
 * Text for a failed API call. The backend sends a code plus an English explanation; when the UI has a
 * translation for the code it is shown in the viewer's language, otherwise the backend text is used so
 * the reason and next step are never lost.
 */
export function apiErrorText(error: unknown, fallback: string): string {
  if (!(error instanceof ApiError)) return fallback
  const data = error.data
  const code = data && typeof data === 'object' && !Array.isArray(data) && typeof data.code === 'string' ? data.code : ''
  if (code) {
    const key = `executionPlan.errors.${code}`
    if (i18n.exists(key)) return i18n.t(key)
  }
  return error.message || fallback
}
