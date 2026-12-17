// series 行宽度阶梯实测（手输回退模式）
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

await page.goto('http://127.0.0.1:8090/templates/new', { waitUntil: 'domcontentloaded' });
await page.waitForTimeout(1000);
await page.locator('button', { hasText: '＋ 添加卡片' }).first().click();
await page.waitForTimeout(600);
await page.locator('.card-editor label.field:has-text("类型") .ddsel-trigger').first().click();
await page.waitForTimeout(400);
await page.locator('.ddsel-panel .ddsel-opt', { hasText: 'chart（时序图）' }).first().click();
await page.waitForTimeout(500);
await page.locator('button', { hasText: '＋ 添加数据源' }).first().click();
await page.waitForTimeout(500);

const row = page.locator('.card-editor .inline-row').first();
const boxes = await row.locator('input').evaluateAll((els) => els.map((e) => {
  const r = e.getBoundingClientRect();
  return { w: Math.round(r.width), ph: e.placeholder };
}));
const trigW = await row.locator('.cp-btn, .ddsel-trigger').first().evaluate((e) => Math.round(e.getBoundingClientRect().width));
const btns = await row.locator('button').evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().width)));
console.log('inputs:', JSON.stringify(boxes));
console.log('color btn width:', trigW, 'buttons:', JSON.stringify(btns));
await row.screenshot({ path: '/tmp/opencode/series-row.png' });
await browser.close();
console.log('DONE');
