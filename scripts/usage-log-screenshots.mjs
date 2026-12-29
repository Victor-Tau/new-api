// GitHub-hosted visual checks use the release console with synthetic data only.
import { mkdir, realpath } from 'node:fs/promises'
import { join, sep } from 'node:path'
import { chromium } from 'playwright-core'

const origin = 'https://fixture.invalid'
const dist = await realpath('web/dist')
const now = Math.floor(Date.now() / 1000)
const user = {
  id: 1, role: 100, status: 1, username: 'demo', display_name: '演示管理员',
  group: 'default', quota: 500000, setting: JSON.stringify({ language: 'zhCN' }),
}
const auth = {
  user, access_token: 'fixture-only', token_type: 'Bearer',
  access_expires_at: now + 3600,
  session: {
    sid: 'fixture-session', current: true, login_method: 'fixture',
    ip: '192.0.2.1', user_agent: 'Playwright', created_at: now - 60,
    last_active_at: now, expires_at: now + 3600,
  },
}

function sample(id, upload, timing, attempt) {
  const ws = timing.transport === 'ws'
  return {
    id, user_id: user.id, username: user.username, token_name: 'demo',
    channel: 2, channel_name: 'CPR Demo', model_name: 'demo-model',
    token_id: 1, group: 'default', ip: '192.0.2.1', type: 2,
    created_at: now - (4 - id) * 60, is_stream: true, content: '',
    prompt_tokens: 2048, completion_tokens: 128, quota: 2560,
    use_time: Math.floor(timing.elapsed_ms / 1000),
    request_id: 'newapi_demo_' + id + (ws ? '-ws-0' : ''),
    inbound_session_id: 'session_demo_' + id,
    other: JSON.stringify({
      request_path: '/v1/responses', group_ratio: 1, model_ratio: 1,
      model_price: -1, completion_ratio: 4,
      stream_status: { status: 'ok', end_reason: 'done', response_status: 'completed' },
      timing: { ...timing, first_event_is_created: true, upstream_created_ms: timing.first_event_ms },
      admin_info: {
        use_channel: ['2'],
        timing: {
          request_encoding: 'identity', request_body_bytes: upload.original_bytes,
          request_body_read_ms: 2.5, channel_select_ms: 1.2, token_count_ms: 12,
          settlement_ms: 0.7, attempt_count: 1,
          attempts: [{
            channel_id: 2, protocol: ws ? 'WS' : 'HTTP/2.0', status: ws ? 101 : 200,
            gateway_request_id: ws ? undefined : 'gateway_demo_' + id,
            upstream_request_id: 'request_demo_' + id, response_id: 'response_demo_' + id,
            upstream_created_ms: timing.first_event_ms,
            upstream_in_progress_ms: timing.upstream_in_progress_ms,
            upload, ...attempt,
          }],
        },
      },
    }),
  }
}

const items = [
  sample(3, {
    protocol: 'cpr-http', encoding: 'cpr-delta', original_bytes: 2189980,
    encoded_bytes: 27440, reused_bytes: 2162688, encode_ms: 0.026,
  }, {
    elapsed_ms: 22234, first_event_ms: 1405.732, upstream_in_progress_ms: 1417,
    first_reasoning_ms: 21334, first_tool_call_ms: 21336, first_output_wait_ms: 19930.268,
  }, {
    start_ms: 235.09, duration_ms: 563, upstream_ttfb_ms: 562.287,
    upstream_conn_reused: true, upstream_connect_ms: 0.3, upstream_write_ms: 4.1,
  }),
  sample(2, {
    protocol: 'cpr-ws', encoding: 'cpr-full-zstd', original_bytes: 149203,
    encoded_bytes: 30172, encode_ms: 1.24,
  }, {
    transport: 'ws', elapsed_ms: 4720, first_event_ms: 320, upstream_in_progress_ms: 326,
    first_text_ms: 850, first_output_wait_ms: 530,
  }, {
    start_ms: 42, duration_ms: 192, ws_turn: 1, ws_first_frame_ms: 192,
    ws_compression: 'none', upstream_connect_ms: 101, upstream_write_ms: 5,
  }),
  sample(1, {
    protocol: 'direct-http', encoding: 'identity', original_bytes: 9124,
    encoded_bytes: 9124, resource: 'upload_buffer', fallback_reason: 'upload_buffer_busy',
  }, {
    elapsed_ms: 6834, first_event_ms: 680, upstream_in_progress_ms: 700,
    first_text_ms: 1550, first_output_wait_ms: 870,
  }, {
    start_ms: 90, duration_ms: 490, upstream_ttfb_ms: 488,
    upstream_conn_reused: true, upstream_write_ms: 0.9,
  }),
]

const api = new Map([
  ['/api/setup', { status: true }],
  ['/api/notice', ''],
  ['/api/subscription/admin/plans', []],
  ['/api/status', { system_name: 'New API', version: 'v0.5.4', setup: true, quota_per_unit: 500000 }],
  ['/api/user/auth/refresh', auth],
  ['/api/user/self', user],
  ['/api/group', ['default']],
  ['/api/log', { items, page: 1, page_size: 100, total: items.length }],
  ['/api/log/stat', { quota: 7680, rpm: 3, tpm: 6528 }],
])

const personal = items.map(item => {
  const { timing } = JSON.parse(item.other)
  const { first_event_ms, first_text_ms, elapsed_ms, transport } = timing
  return {
    ...item,
    channel_name: '',
    other: JSON.stringify({
      timing: { first_event_ms: transport === 'ws' ? undefined : first_event_ms, first_text_ms, elapsed_ms },
      model_ratio: 1, group_ratio: 1, completion_ratio: 4, model_price: -1,
    }),
  }
})
api.set('/api/log/self', { items: personal, page: 1, page_size: 100, total: personal.length })
api.set('/api/log/self/stat', api.get('/api/log/stat'))

async function fixture(route) {
  const url = new URL(route.request().url())
  if (url.origin !== origin) return route.abort()
  const path = url.pathname.replace(/\/$/, '')
  if (path.startsWith('/api/')) {
    return route.fulfill({ json: { success: true, message: '', data: api.get(path) ?? null } })
  }
  const asset = path === '/usage-logs/common' ? 'index.html' : path
  const file = await realpath(join(dist, asset)).catch(() => null)
  if (!file?.startsWith(dist + sep)) return route.fulfill({ status: 404 })
  return route.fulfill({ path: file })
}

async function capture(browser, name, viewport, self) {
  const context = await browser.newContext({
    viewport, locale: 'zh-CN', colorScheme: name === 'mobile' ? 'dark' : 'light', timezoneId: 'Asia/Shanghai', reducedMotion: 'reduce',
    isMobile: name === 'mobile', hasTouch: name === 'mobile', serviceWorkers: 'block',
  })
  const page = await context.newPage()
  page.setDefaultTimeout(12000)
  page.on('pageerror', (error) => console.error(name, error.message))
  page.on('console', msg => {
    if (msg.type() === 'error') console.error(name, msg.text().slice(0, 500))
  })
  const shot = (state) => page.screenshot({
    path: 'screenshots/' + name + '-' + state + '.png', animations: 'disabled',
  })
  try {
    await page.route('**/*', fixture)
    await context.addCookies([{ url: origin, name: 'sidebar_state', value: 'false' }])
    await page.goto(origin + '/usage-logs/common')
    const timing = page.getByRole('button', { name: /耗时明细|Timing details/ }).first()
    const transfer = page.getByRole('button', { name: /cpr-delta/ }).first()
    if (self) {
      const text = page.getByText(/^(首字|First token)$/).first()
      await text.waitFor()
      await page.getByText(/^(首 SSE|First SSE)$/).first().waitFor()
      await page.getByText(/^(总耗时|Total duration)$/).first().waitFor()
      if (await timing.isVisible() || await transfer.isVisible()) {
        throw new Error('Unexpected diagnostics in personal view')
      }
      await page.evaluate(() => document.fonts.ready.then(() => true))
      await text.scrollIntoViewIfNeeded()
      await shot('self')
      return
    }
    await transfer.waitFor()
    await timing.waitFor()
    await page.evaluate(() => document.fonts.ready.then(() => true))
    await transfer.scrollIntoViewIfNeeded()
    await shot('list')
    for (const [state, button, expected] of [
      ['timeline', timing, /1,417\s*(?:毫秒|ms)/],
      ['transfer', transfer, /27,440\s*B/],
    ]) {
      await button.click()
      const panel = page.locator('[data-slot="popover-content"]').filter({ hasText: expected })
      await panel.waitFor()
      await shot(state)
      await page.keyboard.press('Escape')
      await panel.waitFor({ state: 'hidden' })
    }
  } catch (error) {
    console.error(name, await page.evaluate(() => document.body.innerText.slice(0, 1000)))
    await shot('diagnostic')
    throw error
  } finally {
    await context.close()
  }
}

await mkdir('screenshots', { recursive: true })
const browser = await chromium.launch({ channel: 'chrome' })
try {
  for (const [name, viewport] of [
    ['desktop', { width: 1920, height: 980 }],
    ['mobile', { width: 390, height: 844 }],
  ]) {
    try {
      for (const self of [false, true]) {
        user.role = self ? 1 : 100
        user.display_name = self ? '演示用户' : '演示管理员'
        await capture(browser, name, viewport, self)
      }
    } catch (error) {
      console.error(error)
      process.exitCode = 1
    }
  }
} finally {
  await browser.close()
}
