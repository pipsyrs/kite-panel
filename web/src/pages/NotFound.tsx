import { Link } from 'react-router'
import { Compass } from 'lucide-react'
import { buttonClass, Card, EmptyState } from '../components/ui'
import { useBranding } from '../lib/branding'
import { useDocumentTitle } from '../lib/hooks'
import { useT } from '../lib/i18n'

export default function NotFound() {
  const t = useT()
  const { panelName } = useBranding()
  useDocumentTitle(t('Page not found'), panelName)
  return (
    <Card>
      <h1 className="sr-only">{t('Page not found')}</h1>
      <EmptyState
        icon={<Compass className="size-6" />}
        title={t('Page not found')}
        description={t('The page you are looking for does not exist or you do not have access to it.')}
        action={
          <Link to="/" className={buttonClass()}>
            {t('Back to dashboard')}
          </Link>
        }
      />
    </Card>
  )
}
