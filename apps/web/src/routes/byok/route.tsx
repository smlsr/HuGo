import { PersonalByokModelsPanel } from './PersonalByokModelsPanel';

/**
 * S55 — User Personal BYOK & Models (`/settings/models`).
 * Allows any signed-in user to vault personal BYOK provider keys, manage
 * personal bot-selectable models, and view all three tiers of models available
 * to their bots with explicit Cloud Bifrost vs Direct-to-Provider routing labels.
 */
export function ByokModelsRoute() {
  return (
    <section data-testid="screen-my-byok-models" className="space-y-4">
      <header className="space-y-1">
        <h1 className="m-0 text-xl font-semibold">Personal BYOK &amp; Bot Models</h1>
        <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
          Configure your own personal provider keys and models for direct-to-provider usage from your
          bots, alongside HuGo Inference and Team/Org models.
        </p>
      </header>
      <PersonalByokModelsPanel />
    </section>
  );
}
