import { Cloud } from './Cloud'
import { Plugins } from './Plugins'
import { SettingsPage } from './Settings'
import { Subscriptions } from './Subscriptions'
import { Toolbox } from './Toolbox'
import '@/styles/centers.css'

export function Center({ page }: { page: 'settings' | 'plugins' | 'subscriptions' | 'cloud' | 'toolbox' }) {
  return <section className="center-page" aria-labelledby="center-title">
    {page === 'toolbox' && <Toolbox />}
    {page === 'settings' && <SettingsPage />}
    {page === 'plugins' && <Plugins />}
    {page === 'subscriptions' && <Subscriptions />}
    {page === 'cloud' && <Cloud />}
  </section>
}
