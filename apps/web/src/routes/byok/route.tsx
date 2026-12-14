import { PersonalJevRoutingPanel } from '../jev-routing';
import { PersonalByokModelsPanel } from './PersonalByokModelsPanel';

/**
 * S55 — User Personal BYOK & Models (`/settings/models`).
 * Allows any signed-in user to vault personal BYOK provider keys, manage
 * personal bot-selectable models, manage personal JEV routing profiles when
 * enabled by Team policy, and view all three tiers of available models with
 * explicit Cloud Bifrost vs Direct-to-Provider routing labels.
 */
export function ByokModelsRoute() {
  return (
    <section data-testid="screen-my-byok-models" className="space-y-6">
      <header className="space-y-1">
        <h1 className="m-0 text-xl font-semibold">Personal BYOK &amp; Bot Models</h1>
        <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
          Configure your own personal provider keys and models for direct-to-provider usage from your
          bots, maintain personal JEV Auto/Custom routing profiles, and browse HuGo Inference and
          Team/Org models.
        </p>
      </header>
      <PersonalByokModelsPanel />
      <PersonalJevRoutingPanel />
    </section>
  );
}
