# Playwright starter

`tests/playwright/` is created by CON-VERIFY-HARNESS; these catalogs drive `suite/screens.spec.ts` and `suite/clickables.spec.ts` (VER-PW-JOURNEYS). Example of the generated shape:

```ts
import { test, expect } from '@playwright/test';
import clickables from '../../plan/cases/ui/clickables.yaml';
for (const c of clickables.clickables) {
  test(`${c.screen} ${c.testid}`, async ({ page }) => {
    await page.goto(c.route.replace(':botId', process.env.SEED_BOT_ID!));
    await page.getByTestId(c.testid).click();
    // assertion for: c.expect (implemented per clickable in the suite)
  });
}
```
