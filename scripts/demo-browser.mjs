// Run via TestDemoBrowser. The disposable fixture passes credentials on stdin.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core')
const fixture = JSON.parse(readFileSync(0, 'utf8'))
const origin = new URL(fixture.origin)
assert.equal(origin.hostname, '127.0.0.1')
const browser = await chromium.launch({
  executablePath: process.env.TEST_CHROMIUM,
})
try {
  const context = await browser.newContext({
    ignoreHTTPSErrors: true,
    locale: 'en-US',
    viewport: { width: 1280, height: 860 },
  })
  const page = await context.newPage()
  page.setDefaultTimeout(12000)
  const illegal = []
  const errors = []
  page.on('pageerror', (error) => errors.push(error.name))
  page.on('framenavigated', (frame) => {
    if (
      frame === page.mainFrame() &&
      !frame.url().startsWith(fixture.origin + '/platform/')
    )
      illegal.push(new URL(frame.url()).pathname)
  })
  page.on('response', (response) => {
    const url = new URL(response.url())
    if (
      url.pathname.startsWith('/platform/api/demo/') &&
      response.status() >= 400
    )
      errors.push(url.pathname + ' ' + response.status())
  })
  const button = (name) => page.getByRole('button', { name, exact: true })
  const open = async (side) => {
    await button('User testing demo').click()
    const name = side === 'enterprise' ? 'B · Enterprise' : 'C · Personal'
    await page.getByRole('menuitem', { name }).click()
    await page.waitForURL(fixture.origin + '/platform/demo/' + side)
  }
  const signIn = async (username, password) => {
    await page.locator('#demo-account').fill(username)
    await page.locator('#demo-password').fill(password)
    await button('Sign in to demo').click()
  }
  const testKey = async (side) => {
    const key = page.locator('li').getByText('[Demo] ' + side, { exact: true })
    await page.locator('#demo-key').fill(side)
    await button('Create test key').click()
    await key.waitFor()
    await page.reload()
    await key.waitFor()
    await button('Delete').click()
    await page
      .getByRole('alertdialog')
      .getByRole('button', { name: 'Delete', exact: true })
      .click()
    await key.waitFor({ state: 'detached' })
    await page.reload()
    await page.locator('#demo-key').waitFor()
    await page.getByText('No Data', { exact: true }).last().waitFor()
    assert.equal(await key.count(), 0)
    console.log(
      side + ' signed in, read, created, reloaded and deleted test key'
    )
  }
  try {
    const denied = await context.request.get(
      fixture.origin + '/platform/api/demo/enterprise'
    )
    assert.equal(denied.status(), 401)
    await page.goto(fixture.origin + '/platform/demo/retail')
    await page.waitForURL((url) => url.pathname === '/platform/sign-in')
    assert.equal(await button('User testing demo').count(), 0)
    await context.addCookies([
      {
        name: 'new_api_refresh',
        value: fixture.refresh,
        domain: '127.0.0.1',
        path: '/platform/api/user/auth',
        secure: true,
        httpOnly: true,
        sameSite: 'Strict',
      },
      {
        name: 'new_api_has_session',
        value: '1',
        domain: '127.0.0.1',
        path: '/platform/',
        secure: true,
        sameSite: 'Strict',
      },
    ])
    await page.goto(fixture.origin + '/platform/')
    await page.waitForURL('**/platform/security')
    const adminPage = page.url()
    await open('enterprise')
    await page.locator('#demo-site').fill('acme')
    await signIn('customer', fixture.initial)
    await page.locator('#demo-confirm').waitFor()
    await page.locator('#demo-password').fill(fixture.enterprise)
    await page.locator('#demo-confirm').fill(fixture.enterprise)
    await button('Activate account').click()
    await button('Sign in to demo').waitFor()
    await signIn('customer', fixture.enterprise)
    await page.getByText('Acme /acme/', { exact: true }).waitFor()
    await testKey('enterprise')
    await page.setViewportSize({ width: 375, height: 812 })
    await open('retail')
    await signIn('test-limited', fixture.retail)
    await page.getByText('test-limited', { exact: true }).waitFor()
    await page.locator('#demo-key').fill('denied')
    const attempt = page.waitForResponse((response) => {
      const req = response.request()
      return (
        new URL(response.url()).pathname === '/platform/api/demo/retail' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'create'
      )
    })
    await button('Create test key').click()
    const denial = await (await attempt).json()
    assert.equal(denial.success, false)
    assert.equal(denial.customer_status, 403)
    await page.getByText('Unauthorized, insufficient privileges').waitFor()
    await button('Sign out of demo').click()
    await button('Sign in to demo').waitFor()
    console.log('Retail write denied and shown for an account without grants')
    await signIn('test-retail', fixture.retail)
    await page.getByText('test-retail', { exact: true }).waitFor()
    await testKey('retail')
    await button('Sign out of demo').click()
    await button('Sign in to demo').waitFor()
    await open('enterprise')
    await page.getByText('Acme /acme/', { exact: true }).waitFor()
    await button('Sign out of demo').click()
    await page.locator('#demo-site').waitFor()
    assert.equal(await page.locator('#demo-site').inputValue(), '')
    await page.locator('#demo-site').fill('different-organization')
    await signIn('customer', fixture.enterprise)
    await page
      .getByText('Check the registered organization path.', { exact: true })
      .waitFor()
    assert.equal(
      await page.getByText('Acme /acme/', { exact: true }).count(),
      0
    )
    await page.getByText('Back to admin console', { exact: true }).click()
    await page.waitForURL(adminPage)
    await button('User testing demo').waitFor()
    assert.deepEqual(illegal, [])
    assert.deepEqual(errors, [])
    console.log(
      'Desktop and narrow navigation, independent logout and admin return verified'
    )
  } catch (error) {
    console.error(
      'Demo test failed at',
      new URL(page.url()).pathname,
      'with',
      error.name,
      errors
    )
    console.error(
      'Step',
      error.stack
        ?.split('\n')
        .filter((line) => line.includes('demo-browser.mjs'))
    )
    console.error(
      'Visible controls',
      await page.getByRole('button').allTextContents()
    )
    console.error('Messages', await page.getByRole('alert').allTextContents())
    process.exitCode = 1
  }
} finally {
  await browser.close()
}
