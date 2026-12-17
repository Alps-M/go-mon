// 最终回归：op 下拉分组选项可选性 + 版式一次性核验
import { chromium } from 'playwright-core';
import sparticuz from '@sparticuz/chromium';
import crypto from 'node:crypto';

const exe = await sparticuz.executablePath();
const now = Math.floor(Date.now() / 1000);
const exp = now + 3600;
const mac = crypto.createHmac('sha256', Buffer.from(process.env.SESSION_KEY, 'hex')).update(`1:${exp}`).digest('hex');

const browser = await chromium.launch({ executablePath: exe, args: sparticuz.args });
const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
await ctx.addCookies([{ name: 'go-mon_session', value: `1:${exp}:${mac}`, url: 'http://127.0.0.1:8090' }]);
const page = await ctx.newPage();
const errors = [];
page.on('pageerror', (e) => errors.push('pageerror: ' + e.message));

await page.goto('http://127.0.0.1:8090/templates/new', { waitUntil: 'domcontentloaded' });
await page.waitForTimeout(1200);
await page.locator('button', { hasText: '＋ 添加卡片' }).first().click({ timeout: 8000 });
await page.waitForTimeout(600);
await page.locator('.card-editor label.field:has-text("类型") .ddsel-trigger').first().click();
await page.waitForTimeout(400);
await page.locator('.ddsel-panel .ddsel-opt', { hasText: 'rate（两指标比值）' }).first().click();
await page.waitForTimeout(700);

// 分子 op 下拉：开 → 列出全部符号选项 → 选「≥」→ 重开选「正则」
const opT = page.locator('.inline-row .w-op.ddsel-trigger').first();
await opT.scrollIntoViewIfNeeded();
await opT.click();
await page.waitForTimeout(400);
const opts = await page.locator('.ddsel-panel .ddsel-opt').allTextContents();
console.log('panel options:', JSON.stringify(opts));
await page.locator('.ddsel-panel .ddsel-opt', { hasText: '≥' }).first().click();
await page.waitForTimeout(300);
console.log('after pick:', JSON.stringify((await opT.textContent()).trim()));
await opT.click(); await page.waitForTimeout(300);
await page.locator('.ddsel-panel .ddsel-opt', { hasText: '正则' }).first().click();
await page.waitForTimeout(300);
console.log('final:', JSON.stringify((await opT.textContent()).trim()));
// 分母 op 也随即验证一次
const opD = page.locator('.inline-row .w-op.ddsel-trigger').nth(1);
await opD.click(); await page.waitForTimeout(300);
await page.locator('.ddsel-panel .ddsel-opt', { hasText: '不包含' }).first().click();
await page.waitForTimeout(300);
console.log('denominator op:', JSON.stringify((await opD.textContent()).trim()));
await page.screenshot({ path: '/tmp/opencode/final-rate.png', fullPage: true });
console.log('JS ERRORS:', errors.length ? errors.join(' || ').slice(0, 600) : 'none');
await browser.close();
console.log('DONE');
