// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only
//
// Opens one page of Superset as a person would and prints, as JSON, the
// status and any error of each answer that carried a query's result.
//
//   node superset.js dashboard ID | chart ID | sqllab DATABASE_ID

const { chromium } = require('playwright');

const [page_, id] = process.argv.slice(2);
const site = 'http://superset:8088';

async function main() {
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1600, height: 1600 } });
  const page = await context.newPage();
  await page.goto(`${site}/login/`);
  await page.locator('input#username, input[name=username]').first().fill('ada');
  await page.locator('input#password, input[name=password]').first().fill('characterize');
  await Promise.all([
    page.waitForURL((url) => !url.pathname.startsWith('/login')),
    page.keyboard.press('Enter'),
  ]);

  const answers = [];
  const pending = [];
  page.on('response', (response) => {
    const { pathname } = new URL(response.url());
    if (!pathname.startsWith('/api/v1/chart/data') && !pathname.startsWith('/api/v1/async_event')) return;
    pending.push(
      response
        .json()
        .then((body) => {
          const jobs = pathname.startsWith('/api/v1/async_event') ? (body.result ?? []) : [body];
          for (const job of jobs) {
            answers.push({
              path: pathname,
              status: response.status(),
              job: job.status,
              rows: job.result?.[0]?.rowcount,
              errors: job.errors ?? job.message,
            });
          }
        })
        .catch(() => {}),
    );
  });
  const finished = (n) => answers.filter((a) => a.status !== 202 && a.job !== 'pending' && a.job !== 'running').length >= n;
  const settle = async (n) => {
    for (let i = 0; i < 120 && !finished(n); i += 1) await page.waitForTimeout(500);
    await page.waitForTimeout(1000);
    await Promise.all(pending);
  };

  if (page_ === 'dashboard') {
    await page.goto(`${site}/superset/dashboard/${id}/`);
    await settle(2);
  } else if (page_ === 'chart') {
    await page.goto(`${site}/explore/?slice_id=${id}`);
    await settle(1);
  } else {
    await page.goto(`${site}/sqllab/`);
    const answer = await page.evaluate(async (database) => {
      const token = await (await fetch('/api/v1/security/csrf_token/')).json();
      const response = await fetch('/api/v1/sqllab/execute/', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRFToken': token.result },
        body: JSON.stringify({
          client_id: 'characteri',
          database_id: Number(database),
          runAsync: false,
          catalog: 'lake',
          schema: 'sales',
          sql: 'SELECT order_day, amount FROM lake.sales.daily',
          sql_editor_id: '1',
          tab: 'Untitled Query 1',
          queryLimit: 100,
          expand_data: true,
        }),
      });
      const body = await response.json();
      return { status: response.status, rows: body.data?.length, errors: body.errors ?? body.message };
    }, id);
    answers.push({ path: '/api/v1/sqllab/execute/', ...answer });
  }
  console.log(JSON.stringify(answers));
  await browser.close();
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
