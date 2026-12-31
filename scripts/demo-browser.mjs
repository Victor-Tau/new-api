// Run via TestDemoBrowser. The disposable fixture passes credentials on stdin.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core')
const fixture = JSON.parse(readFileSync(0, 'utf8'))
const origin = new URL(fixture.origin)
assert.equal(origin.hostname, '127.0.0.1')
const personal = new URL(fixture.personal)
assert.equal(personal.protocol, 'https:')
assert.equal(personal.hostname, 'localhost')
const retailRoot = personal.origin + '/retail/'
const browser = await chromium.launch({
  executablePath: process.env.TEST_CHROMIUM,
  args: ['--disable-gpu'],
})
try {
  const context = await browser.newContext({
    ignoreHTTPSErrors: true,
    locale: 'en-US',
    viewport: { width: 1280, height: 860 },
  })
  context.setDefaultTimeout(20000)
  const page = await context.newPage()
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
  const openEnterprise = async () => {
    await button('User testing demo').click()
    await page.getByRole('menuitem', { name: 'B · Enterprise' }).click()
    await page.waitForURL(fixture.origin + '/platform/demo/enterprise')
  }
  const personalLogin = async (username, narrow) => {
    const before = page.url()
    await button('User testing demo').click()
    const link = page.getByRole('menuitem', {
      name: 'C · Personal',
      exact: true,
    })
    const [customer, navigation] = await Promise.all([
      context.waitForEvent('page'),
      context.waitForEvent('request', {
        predicate: (request) =>
          request.isNavigationRequest() && request.url() === retailRoot,
      }),
      link.click(),
    ])
    const headers = await navigation.allHeaders()
    assert.ok(!headers.authorization && !headers.cookie && !headers.referer)
    assert.equal(page.url(), before)
    await customer.setViewportSize(
      narrow ? { width: 375, height: 812 } : { width: 1280, height: 860 }
    )
    await customer.waitForURL(retailRoot)
    assert.ok(
      await customer.evaluate(
        () => window.opener === null && !document.referrer
      )
    )
    customer.on('pageerror', (error) => errors.push(error.name))
    customer.on('framenavigated', (frame) => {
      if (
        frame === customer.mainFrame() &&
        !frame.url().startsWith(retailRoot)
      ) {
        illegal.push(new URL(frame.url()).pathname)
      }
    })
    if (narrow)
      await customer
        .getByRole('button', { name: 'Toggle navigation menu' })
        .click()
    await customer.locator('a[href="/retail/sign-in"]:visible').first().click()
    await customer.locator('input[name=username]').fill(username)
    await customer.locator('input[name=password]').fill(fixture.retail)
    await customer.locator('form button[type=submit]').first().click()
    await customer.waitForURL((url) =>
      url.pathname.startsWith('/retail/dashboard')
    )
    const account = customer.getByRole('button', { name: 'Account menu' })
    await account.waitFor()
    assert.equal(
      await customer.getByRole('button', { name: 'User testing demo' }).count(),
      0
    )
    await customer.reload()
    await account.click()
    await customer.getByText(username, { exact: true }).first().waitFor()
    await customer.keyboard.press('Escape')
    return customer
  }
  const logout = async (customer) => {
    await customer.getByRole('button', { name: 'Account menu' }).click()
    await customer.getByRole('menuitem', { name: 'Sign out' }).click()
    await customer
      .getByRole('alertdialog')
      .getByRole('button', { name: 'Sign out' })
      .click()
    await customer.waitForURL(retailRoot + 'sign-in')
    await customer.reload()
    await customer.locator('input[name=username]').waitFor()
    assert.ok(
      !(await context.cookies(retailRoot + 'api/user/auth')).some(
        (cookie) => cookie.name === 'new_api_refresh'
      )
    )
    await customer.close()
    await page.bringToFront()
  }
  const customerKey = async (customer, authorized) => {
    await customer.goto(retailRoot + 'keys')
    await customer.getByRole('button', { name: 'Create API Key' }).click()
    const form = customer.locator('#api-key-form')
    await form.locator('input[name=name]').fill('[Demo] retail')
    if (authorized) {
      await form.locator('[role=combobox]').first().click()
      await customer.locator('[data-auto-group-effect=option]').click()
    }
    await form.getByRole('switch', { name: 'Unlimited Quota' }).click()
    await form.locator('input[name=remain_quota_dollars]').fill('0')
    const saved = customer.waitForResponse(
      (response) =>
        response.url().startsWith(retailRoot + 'api/token/') &&
        response.request().method() === 'POST'
    )
    await customer.getByRole('button', { name: 'Save changes' }).click()
    const result = await saved
    if (!authorized) {
      assert.equal(result.status(), 403)
      await customer
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      return
    }
    assert.equal(result.status(), 200)
    assert.equal((await result.json()).success, true)
    const key = customer.getByText('[Demo] retail', { exact: true }).first()
    await key.waitFor()
    await customer.reload()
    await key.waitFor()
    const detail = customer.waitForResponse(
      (response) =>
        response.request().method() === 'GET' &&
        /^\/retail\/api\/token\/\d+$/.test(new URL(response.url()).pathname)
    )
    await customer.getByRole('button', { name: 'Edit', exact: true }).click()
    const item = await detail
    assert.equal(item.status(), 200)
    assert.equal((await item.json()).data.name, '[Demo] retail')
    await customer
      .getByRole('dialog')
      .getByRole('button', { name: 'Close', exact: true })
      .first()
      .click()
    await customer
      .getByRole('button', { name: 'Open menu', exact: true })
      .last()
      .click()
    await customer.getByRole('menuitem', { name: 'Delete' }).click()
    const deletion = customer.waitForResponse(
      (response) =>
        response.request().method() === 'DELETE' &&
        response.url().startsWith(retailRoot + 'api/token/')
    )
    await customer
      .getByRole('alertdialog')
      .getByRole('button', { name: 'Delete' })
      .click()
    const deleted = await deletion
    assert.equal(deleted.url(), item.url())
    assert.equal(deleted.status(), 200)
    assert.equal((await deleted.json()).success, true)
    await key.waitFor({ state: 'detached' })
    const after = customer.waitForResponse(
      (response) =>
        response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/retail/api/token/'
    )
    await customer.reload()
    assert.equal((await (await after).json()).data.total, 0)
    assert.equal(await key.count(), 0)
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
    assert.equal(
      (
        await context.request.get(fixture.origin + '/platform/api/demo/retail')
      ).status(),
      401
    )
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
    await openEnterprise()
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
    const customer = await personalLogin('test-retail', false)
    for (const route of [
      'dashboard/models',
      'playground',
      'usage-logs/common',
      'wallet',
      'profile',
    ]) {
      await customer.goto(retailRoot + route)
      await customer.getByRole('button', { name: 'Account menu' }).waitFor()
      assert.equal(new URL(customer.url()).pathname, '/retail/' + route)
    }
    await customerKey(customer, true)
    await logout(customer)
    await page.setViewportSize({ width: 375, height: 812 })
    const limited = await personalLogin('test-limited', true)
    await customerKey(limited, false)
    await logout(limited)
    console.log(
      'Retail bundle login, navigation, key lifecycle, denied write and logout verified in independent tabs'
    )
    await page.reload()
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
    for (const tab of context.pages()) {
      if (tab === page || !tab.url().startsWith(retailRoot)) continue
      console.error('Customer page', new URL(tab.url()).pathname)
      console.error(
        'Customer fields',
        await tab
          .locator('input:visible')
          .evaluateAll((inputs) => inputs.map((el) => el.getAttribute('name')))
      )
      console.error(
        'Customer links',
        await tab
          .locator('a:visible')
          .evaluateAll((items) => items.map((el) => new URL(el.href).pathname))
      )
      console.error(
        'Controls',
        await tab
          .getByRole('button')
          .evaluateAll((buttons) =>
            buttons
              .filter((button) => button.offsetWidth)
              .map(
                (button) =>
                  button.getAttribute('aria-label') ||
                  button.getAttribute('data-slot')
              )
          )
      )
    }
    process.exitCode = 1
  }
} finally {
  await browser.close()
}
