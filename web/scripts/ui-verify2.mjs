// 验证 table(LLD) 与 chart(series) 行的宽度阶梯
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

async function addWithType(label) {
  await page.locator('button', { hasText: '＋ 添加卡片' }).first().click();
  await page.waitForTimeout(600);
  const editors = page.locator('.card-editor');
  const last = editors.nth((await editors.count()) - 1);
  await last.locator('label.field:has-text("类型") .ddsel-trigger').click();
  await page.waitForTimeout(400);
  await page.locator('.ddsel-panel .ddsel-opt', { hasText: label }).first().click();
  await page.waitForTimeout(600);
  return last;
}

// LLD 表卡
const tbl = await addWithType('table（LLD 实例表格）');
await tbl.scrollIntoViewIfNeeded();
await tbl.locator('button', { hasText: '＋ 添加列' }).first().click();
await page.waitForTimeout(600);
console.log('LLD from trigger count:', await tbl.locator('.inline-row .ddsel-trigger').count());
const fromBox = await tbl.locator('.inline-row .ddsel-trigger').first().boundingBox();
const macroBox = await tbl.locator('.inline-row .ddsel-trigger').nth(1).boundingBox();
console.log('from box:', JSON.stringify(fromBox));
console.log('macro box:', JSON.stringify(macroBox));
await tbl.screenshot({ path: '/tmp/opencode/lld-row.png' });

// 时序图卡
const chart = await addWithType('chart（时序图）');
await chart.scrollIntoViewIfNeeded();
await page.waitForTimeout(500);
await chart.screenshot({ path: '/tmp/opencode/chart-row.png' });
console.log('JS ERRORS:', errors.length ? errors.join(' || ').slice(0, 800) : 'none');
await browser.close();
console.log('DONE');
