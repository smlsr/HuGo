import { annotateCase, expect, test } from '../fixtures/personas.js';

const ATLAS_BOX_ID = '01J0SEED000000000000CMP001';

test.describe('S08 Terminal and files (WEB-TERMINAL-FILES)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: opens /computers/:computerId/tools and exercises term-input, file-open, file-upload, and proc-kill', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-terminal-files-owner',
        persona: 'owner@acme.test',
        area: 'web',
      });

      const files: Array<{
        path: string;
        name: string;
        is_dir: boolean;
        size: number;
        mode: string;
        mod_time: string;
      }> = [
        {
          path: 'README.md',
          name: 'README.md',
          is_dir: false,
          size: 32,
          mode: '0644',
          mod_time: '2026-12-12T10:00:00Z',
        },
      ];
      let processes = [
        { pid: 1, user: 'root', state: 'S', command: '/sbin/init' },
        { pid: 504, user: 'hugo', state: 'R', command: 'node worker.js' },
      ];

      await page.routeWebSocket(`**/api/v1/computers/${ATLAS_BOX_ID}/terminal**`, (ws) => {
        ws.send(JSON.stringify({ type: 'started', cols: 80, rows: 24 }));
        ws.onMessage((raw) => {
          if (typeof raw !== 'string') return;
          const parsed = JSON.parse(raw) as { type?: string; data?: string };
          if (parsed.type === 'input' && parsed.data) {
            ws.send(
              JSON.stringify({
                type: 'output',
                encoding: 'utf8',
                data: `out: ${parsed.data}`,
              }),
            );
          }
        });
      });

      await page.route(`**/api/v1/computers/${ATLAS_BOX_ID}`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ id: ATLAS_BOX_ID, name: 'Atlas box', state: 'running' }),
        });
      });

      await page.route(`**/api/v1/computers/${ATLAS_BOX_ID}/files**`, async (route) => {
        const url = route.request().url();
        if (url.includes('/files/content')) {
          if (route.request().method() === 'PUT') {
            const body = route.request().postDataJSON() as { path: string; content: string };
            files.push({
              path: body.path,
              name: body.path,
              is_dir: false,
              size: body.content.length,
              mode: '0644',
              mod_time: '2026-12-12T10:10:00Z',
            });
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({
                computer_id: ATLAS_BOX_ID,
                path: body.path,
                bytes_written: body.content.length,
              }),
            });
            return;
          }
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              computer_id: ATLAS_BOX_ID,
              path: 'README.md',
              encoding: 'utf8',
              content: 'Welcome to Atlas companion box.\n',
              size: 32,
              eof: true,
            }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ path: '.', items: files }),
        });
      });

      await page.route(`**/api/v1/computers/${ATLAS_BOX_ID}/processes**`, async (route) => {
        if (route.request().method() === 'POST' && route.request().url().endsWith('/kill')) {
          processes = processes.filter((p) => p.pid !== 504);
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              computer_id: ATLAS_BOX_ID,
              pid: 504,
              signal: 'TERM',
              killed: true,
            }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ items: processes }),
        });
      });

      await page.goto(`/computers/${ATLAS_BOX_ID}/tools`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-terminal-files')).toBeVisible();

      // 1. Terminal (`term-input`)
      const termInput = page.getByTestId('term-input');
      await expect(termInput).toBeEnabled();
      await termInput.fill('pwd');
      await termInput.press('Enter');
      await expect(page.getByTestId('term-output')).toContainText('out: pwd');

      // 2. File open (`file-open`)
      await page.getByTestId('file-open').first().click();
      await expect(page.getByTestId('file-content')).toContainText('Welcome to Atlas companion box.');

      // 3. File upload (`file-upload`)
      await page.getByTestId('file-upload-path').fill('upload-check.txt');
      await page.getByTestId('file-upload-content').fill('uploaded payload');
      await page.getByTestId('file-upload').click();
      await expect(page.getByTestId('file-upload-status')).toContainText('Uploaded upload-check.txt');

      // 4. Process kill (`proc-kill`)
      await page.getByTestId('proc-kill').first().click();
      await expect(page.getByTestId('proc-kill-status')).toContainText('Sent TERM to process 504.');

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC4: viewer lacks computer:control and cannot access tools', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-terminal-files-viewer',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto(`/computers/${ATLAS_BOX_ID}/tools`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-terminal-files')).toBeVisible();
      await expect(page.getByTestId('terminal-files-readonly-pill')).toContainText(
        'Control required',
      );
      await expect(page.getByTestId('proc-kill')).toHaveCount(0);
      expect(pageErrors).toEqual([]);
    });
  });
});
