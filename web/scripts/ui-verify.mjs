// CardsEditor 实测脚本：新建模板 → 加卡 → 切 rate → 验证条件下拉可选 + 版式截图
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
page.on('console', (m) => { if (m.type() === 'error') errors.push('console: ' + m.text()); });

await page.goto('http://127.0.0.1:8090/templates/new', { waitUntil: 'domcontentloaded' });
await page.waitForTimeout(1500);

// + 添加卡片
await page.locator('button', { hasText: '＋ 添加卡片' }).first().click();
await page.waitForTimeout(800);
console.log('card-editor count:', await page.locator('.card-editor').count());

// 类型下拉切 rate
const typeTrigger = page.locator('.card-editor label.field:has-text("类型") .ddsel-trigger').first();
await typeTrigger.click();
await page.waitForTimeout(500);
await page.screenshot({ path: '/tmp/opencode/type-panel.png' });
await page.locator('.ddsel-panel .ddsel-opt', { hasText: 'rate（两指标比值）' }).first().click();
await page.waitForTimeout(800);
await page.screenshot({ path: '/tmp/opencode/after-rate.png', fullPage: true });

// op 条件下拉：打开 → 点「等于 =」→ 验证值条件生效 + 值输入出现
const opTrigger = page.locator('.inline-row .w-op.ddsel-trigger').first();
console.log('op trigger count:', await opTrigger.count());
await opTrigger.scrollIntoViewIfNeeded();
await opTrigger.click();
await page.waitForTimeout(500);
const openCount = await page.locator('.ddsel-panel').count();
console.log('panel open:', openCount);
await page.screenshot({ path: '/tmp/opencode/op-panel.png' });
await page.locator('.ddsel-panel .ddsel-opt', { hasText: '≥' }).first().click();
await page.waitForTimeout(500);
const opText = await opTrigger.textContent();
console.log('op trigger text after pick:', JSON.stringify(opText));
const panelLeft = await page.locator('.ddsel-panel').count();
console.log('panel closed after pick:', panelLeft === 0);
// 截选后状态（值输入应出现）
await page.screenshot({ path: '/tmp/opencode/after-op-pick.png' });

// 改一下采集组→指标 出现选项（验证级联）。先重新打开 op 确认还能选
await opTrigger.click();
await page.waitForTimeout(400);
console.log('op panel open again:', await page.locator('.ddsel-panel .ddsel-opt', { hasText: '≥' }).count());
await page.locator('.ddsel-panel .ddsel-opt', { hasText: '包含' }).first().click();
await page.waitForTimeout(300);
console.log('op text final:', JSON.stringify(await opTrigger.textContent()));

console.log('JS ERRORS:', errors.length ? errors.join(' || ').slice(0, 1200) : 'none');
await browser.close();
console.log('DONE');
