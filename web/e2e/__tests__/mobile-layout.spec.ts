/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { expect, test } from '@playwright/test'

const user = {
  id: 1,
  username: 'mobile-review',
  display_name: 'Mobile review',
  role: 100,
  status: 1,
  group: 'default',
  quota: 500000,
  used_quota: 0,
  request_count: 0,
}

const keys = Array.from({ length: 24 }, (_, index) => ({
  id: index + 1,
  name:
    index === 0
      ? 'Production application with a very long credential name for narrow screens'
      : `Application key ${index + 1}`,
  key: `mobile-fixture-${index + 1}-masked`,
  status: index === 1 ? 2 : 1,
  remain_quota: 500000,
  used_quota: 50000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 1,
  group: 'default',
  auto_groups: [],
  cross_group_retry: false,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
}))

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('i18nextLng', 'en')
    localStorage.setItem('newapi:theme:v1:mode', 'light')
  })
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url())
    let data: unknown = []
    switch (url.pathname) {
      case '/api/status':
        data = {
          system_name: 'Mobile review',
          logo: '/lemonhub-mark.svg',
          register_enabled: true,
          password_login_enabled: true,
          password_register_enabled: true,
          quota_per_unit: 500000,
          quota_display_type: 'USD',
          announcements_enabled: true,
          announcements: [
            {
              id: 'mobile-announcement',
              content:
                'Service announcement with enough text to exercise the narrow banner layout.',
              publishDate: '2026-11-15',
            },
          ],
        }
        break
      case '/api/setup':
        data = { status: true, root_init: true, database_type: 'sqlite' }
        break
      case '/api/user/auth/refresh':
        data = {
          access_token: 'browser-fixture',
          token_type: 'Bearer',
          access_expires_at: Math.floor(Date.now() / 1000) + 3600,
          user,
          session: {
            sid: 'browser-fixture',
            current: true,
            login_method: 'password',
            ip: '127.0.0.1',
            user_agent: 'Mobile regression',
            created_at: 1,
            last_active_at: 1,
            expires_at: Math.floor(Date.now() / 1000) + 3600,
          },
        }
        break
      case '/api/user/self':
        data = user
        break
      case '/api/notice':
      case '/api/home_page_content':
        data = ''
        break
      case '/api/token/':
      case '/api/token/search': {
        const pageIndex = Number(url.searchParams.get('p') ?? 1) - 1
        const size = Number(url.searchParams.get('size') ?? 20)
        const keyword = url.searchParams.get('keyword') ?? ''
        const filtered = keys.filter((key) => key.name.includes(keyword))
        data = {
          items: filtered.slice(pageIndex * size, (pageIndex + 1) * size),
          total: filtered.length,
          page: pageIndex + 1,
          page_size: size,
        }
        break
      }
      case '/api/channel':
        data = {
          items: keys.slice(0, 20).map((key) => ({
            id: key.id,
            name: `Upstream channel ${key.id}`,
            type: 1,
            key: '',
            status: 1,
            created_time: 1,
            test_time: 1,
            response_time: 100,
            balance_updated_time: 1,
            models: 'gpt-4o',
            group: 'default',
            priority: 1,
            weight: 1,
          })),
          total: 20,
        }
        break
      case '/api/channel/priority/order':
        data = { version: 'browser-fixture', items: [] }
        break
      case '/api/user/':
        data = {
          items: keys.slice(0, 20).map((key) => ({
            ...user,
            id: key.id,
            username: `member-${key.id}`,
            display_name: `Member ${key.id}`,
            role: 1,
          })),
          total: 20,
        }
        break
      case '/api/group/':
        data = ['default']
        break
      case '/api/models/':
        data = {
          items: keys.slice(0, 20).map((key) => ({
            id: key.id,
            model_name: `text-model-${key.id}`,
            status: 1,
            sync_official: 0,
            created_time: 1,
            updated_time: 1,
            name_rule: 0,
          })),
          total: 20,
        }
        break
      case '/api/vendors/':
      case '/api/vendors/search':
        data = { items: [], total: 0 }
        break
      case '/api/log':
        data = {
          items: keys.slice(0, 20).map((key) => ({
            id: key.id,
            user_id: 1,
            username: 'mobile-review',
            created_at: 1700000000,
            type: 2,
            content: '',
            token_name: `Usage credential ${key.id}`,
            model_name: `request-model-${key.id}`,
            quota: 100,
            prompt_tokens: 10,
            completion_tokens: 5,
            use_time: 1,
            is_stream: false,
            channel: 1,
            channel_name: 'Upstream channel',
            token_id: key.id,
            group: 'default',
            ip: '',
            other: '{}',
            request_id: `fixture-request-${key.id}`,
            upstream_request_id: '',
          })),
          total: 20,
        }
        break
      case '/api/log/stat':
        data = { quota: 2000, rpm: 1, tpm: 15 }
        break
      case '/api/token/1/key':
        data = { key: 'mobile-browser-fixture-only-not-a-real-credential' }
        break
      case '/api/token/auto-groups':
        data = { groups: ['default'], max_count: 10 }
        break
      case '/api/user/self/groups':
        data = { default: { ratio: 1, desc: 'Default' } }
        break
      case '/api/rewards/summary':
        data = {
          pending_count: 0,
          fixed_count: 0,
          random_count: 0,
          fixed_quota: 0,
        }
        break
    }
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ success: true, data }),
    })
  })
})

test('a long vendor name fits both the options and the selected value when adding a model on a phone', async ({
  page,
}) => {
  const name =
    'VeryLongProviderWithoutSpacesWithAQuiteLongIdentifierForManyChannels'
  await page.setViewportSize({ width: 320, height: 568 })
  await page.route('**/api/vendors/search*', (route) =>
    route.fulfill({
      json: {
        success: true,
        data: {
          items: [{ id: 1, name, status: 1 }],
          total: 1,
          page: 1,
          page_size: 100,
        },
      },
    })
  )
  await page.goto('/models')
  await page.getByRole('button', { name: 'Add Model' }).click()
  const select = page.getByRole('combobox', { name: 'Vendor' })
  await select.click()
  const option = page.getByRole('option', { name })
  await expect(option).toBeVisible()
  expect(await option.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
    true
  )
  await option.click()
  await expect(select).toHaveText(name)
  expect(
    await select.evaluate((el) => el.getBoundingClientRect().right)
  ).toBeLessThanOrEqual(320)
  const label = select.getByText(name, { exact: true })
  expect(
    await label.evaluate(
      (el) =>
        el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight
    )
  ).toBe(true)
})

test('managing vendors on a phone keeps the latest saved data separate from creation', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  const vendors = [
    { id: 1, name: 'Anthropic', status: 1 },
    { id: 2, name: 'DeepSeek', status: 1 },
  ]
  let saved = false
  let finishRefresh!: () => void
  const refresh = new Promise<void>((resolve) => {
    finishRefresh = resolve
  })
  await page.route('**/api/vendors/', (route) => {
    const update = route.request().postDataJSON()
    expect(route.request().method()).toBe('PUT')
    expect(update).toMatchObject({ id: 2, name: 'DeepSeek Cloud', status: 1 })
    vendors[1] = update
    saved = true
    return route.fulfill({ json: { success: true, data: update } })
  })
  await page.route('**/api/vendors/search*', async (route) => {
    if (saved) await refresh
    const p = Number(new URL(route.request().url()).searchParams.get('p'))
    return route.fulfill({
      json: {
        success: true,
        data: {
          items: vendors.slice(p - 1, p),
          total: 2,
          page: p,
          page_size: 1,
        },
      },
    })
  })
  await page.goto('/models')
  await page.getByRole('button', { name: 'Model actions' }).click()
  await page.getByRole('menuitem', { name: 'Manage Vendors' }).click()
  const dialog = page.getByRole('dialog', { name: 'Manage Vendors' })
  await expect(
    dialog.getByRole('button', { name: 'Edit Anthropic' })
  ).toBeVisible()
  await dialog.getByRole('searchbox').fill('deep')
  await expect(dialog.getByText('Anthropic')).toHaveCount(0)
  await dialog.getByRole('button', { name: 'Edit DeepSeek' }).click()
  const edit = page.getByRole('dialog', { name: 'Edit Vendor' })
  await expect(edit.getByLabel('Vendor Name *')).toHaveValue('DeepSeek')
  await edit.getByLabel('Vendor Name *').fill('DeepSeek Cloud')
  await edit.getByRole('button', { name: 'Update' }).click()
  try {
    await expect(
      dialog.getByRole('button', { name: 'Edit DeepSeek' })
    ).toBeDisabled()
  } finally {
    finishRefresh()
  }
  await expect(
    dialog.getByRole('button', { name: 'Edit DeepSeek Cloud' })
  ).toBeEnabled()
  await dialog.getByRole('button', { name: 'Create Vendor' }).click()
  const create = page.getByRole('dialog', { name: 'Create Vendor' })
  await expect(create.getByLabel('Vendor Name *')).toHaveValue('')
})

test('all vendor names stay readable and selectable on a narrow model catalog', async ({
  page,
}) => {
  const vendors = [
    { id: 1, name: 'DeepSeek', icon: 'DeepSeek.Color' },
    { id: 2, name: 'Anthropic' },
    { id: 3, name: 'MiniMax' },
    { id: 4, name: 'OpenAI', icon: 'OpenAI' },
    { id: 5, name: 'Google' },
    { id: 6, name: 'ProviderWithAnUnusuallyLongUnbrokenName' },
  ]
  await page.route('**/api/pricing', (route) =>
    route.fulfill({
      json: {
        success: true,
        vendors,
        data: vendors.map(({ id }) => ({
          vendor_id: id,
          model_name: `model-${id}`,
          quota_type: 0,
          model_ratio: 1,
          completion_ratio: 2,
          enable_groups: ['default'],
        })),
        group_ratio: { default: 1 },
        usable_group: { default: 'default' },
      },
    })
  )
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/pricing')
  const group = page.getByRole('group', { name: 'Vendor', exact: true })
  await group.waitFor()
  await expect(group.getByRole('button')).toHaveCount(vendors.length + 1)
  for (const { name } of vendors) {
    const label = group
      .getByText(name, { exact: true })
      .filter({ visible: true })
    await expect(label).toBeVisible()
    expect(await label.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
      true
    )
  }
  await group.getByRole('button', { name: vendors[5].name }).click()
  await expect(page.getByRole('article')).toHaveCount(1)
  await expect(page.getByRole('article', { name: 'model-6' })).toBeVisible()
  await expect(group.getByRole('button')).toHaveCount(vendors.length + 1)
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth)
  ).toBeLessThanOrEqual(320)
})

for (const viewport of [
  { width: 320, height: 568 },
  { width: 390, height: 664 },
  { width: 430, height: 740 },
  { width: 844, height: 390 },
  { width: 768, height: 600 },
]) {
  test(`keys at ${viewport.width}x${viewport.height} scroll with their overview and filters instead of a collapsed list`, async ({
    page,
  }) => {
    await page.setViewportSize(viewport)
    await page.goto('/keys')
    const firstKey = page.getByText(keys[0].name, { exact: true })
    await expect(firstKey).toBeAttached()
    const banner = page.getByRole('region', { name: 'Latest announcements' })
    if (viewport.height <= 480) {
      await expect(banner).toBeHidden()
      await page
        .getByRole('button', { name: 'Notifications', exact: true })
        .click()
      await page.getByRole('tab', { name: 'Timeline' }).click()
      await expect(
        page
          .getByRole('tabpanel')
          .getByText(/Service announcement with enough text/)
      ).toBeInViewport()
      await page.keyboard.press('Escape')
    } else {
      await expect(banner).toBeVisible()
    }

    // A phone must scroll the whole page content, not a tiny list squeezed
    // between the non-scrolling overview, filters and footer.
    const scrollArea = await firstKey.evaluate((element) => {
      let ancestor = element.parentElement
      while (ancestor) {
        const style = getComputedStyle(ancestor)
        if (
          /(auto|scroll)/.test(style.overflowY) &&
          ancestor.scrollHeight > ancestor.clientHeight
        ) {
          return {
            includesOverview: Boolean(
              ancestor.querySelector('[aria-label="Access overview"]')
            ),
            height: ancestor.clientHeight,
          }
        }
        ancestor = ancestor.parentElement
      }
      return null
    })
    expect(scrollArea?.includesOverview).toBe(true)
    expect(scrollArea?.height).toBeGreaterThan(viewport.height / 2)

    await firstKey.scrollIntoViewIfNeeded()
    await expect(firstKey).toBeInViewport()
    const lastKey = page.getByText('Application key 20', { exact: true })
    await lastKey.scrollIntoViewIfNeeded()
    await expect(lastKey).toBeInViewport()
    const nextPage = page.getByRole('button', {
      name: 'Go to next page',
      exact: true,
    })
    await nextPage.click()
    await expect(
      page.getByText('Application key 24', { exact: true })
    ).toBeAttached()
    await page
      .getByText('Application key 24', { exact: true })
      .scrollIntoViewIfNeeded()
    await expect(
      page.getByText('Application key 24', { exact: true })
    ).toBeInViewport()
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth)
    ).toBeLessThanOrEqual(viewport.width)
  })
}

test('a narrow phone can filter keys and open the full credential without horizontal overflow', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/keys')
  const search = page.getByRole('textbox', {
    name: 'Filter by name',
    exact: true,
  })
  await search.fill('Production')
  await expect(
    page.getByText('Application key 20', { exact: true })
  ).not.toBeAttached()
  await page
    .getByRole('button', { name: 'sk-mobile-fixture-1-masked', exact: true })
    .click()
  await expect(page.locator('input[readonly]')).toHaveValue(
    'sk-mobile-browser-fixture-only-not-a-real-credential'
  )
  const inputBounds = await page.locator('input[readonly]').boundingBox()
  if (!inputBounds) throw new Error('Full credential input is not rendered')
  expect(inputBounds.x).toBeGreaterThanOrEqual(0)
  expect(inputBounds.x + inputBounds.width).toBeLessThanOrEqual(320)
  const inputFitsPopover = await page
    .locator('input[readonly]')
    .evaluate((input) => {
      const popup = input.closest('[data-slot="popover-content"]')
      if (!popup) throw new Error('Credential popover is not rendered')
      const style = getComputedStyle(popup)
      const availableWidth =
        popup.clientWidth -
        Number.parseFloat(style.paddingLeft) -
        Number.parseFloat(style.paddingRight)
      // Layout widths stay stable while the popup's opening animation scales
      // its bounding rectangle; a minimum-width overflow still fails here.
      return (input as HTMLInputElement).offsetWidth <= availableWidth
    })
  expect(inputFitsPopover).toBe(true)
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth)
  ).toBeLessThanOrEqual(320)
})

for (const viewport of [
  { width: 768, height: 640 },
  { width: 1440, height: 900 },
]) {
  test(`keys at ${viewport.width}x${viewport.height} retain usable table scrolling and pagination`, async ({
    page,
  }) => {
    await page.setViewportSize(viewport)
    await page.goto('/keys')
    await expect(
      page.getByRole('article', { name: keys[0].name })
    ).toBeVisible()
    const tableToggle = page.getByRole('button', {
      name: 'Table view',
      exact: true,
    })
    await tableToggle.click()
    await expect(tableToggle).toHaveAttribute('aria-pressed', 'true')
    const lastKey = page
      .getByRole('table')
      .getByText('Application key 20', { exact: true })
    await lastKey.scrollIntoViewIfNeeded()
    await expect(lastKey).toBeInViewport()
    await expect(
      page.getByRole('button', { name: 'Go to next page', exact: true })
    ).toBeInViewport()
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth)
    ).toBeLessThanOrEqual(viewport.width)
  })
}

for (const pageCase of [
  { route: '/channels', lastRecord: 'Upstream channel 20' },
  { route: '/users', lastRecord: 'member-20' },
  { route: '/usage-logs', lastRecord: 'request-model-20' },
  { route: '/models', lastRecord: 'text-model-20' },
]) {
  test(`${pageCase.route} keeps its last record and pagination reachable on a phone`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 664 })
    await page.goto(pageCase.route)
    const lastRecord = page
      .getByText(pageCase.lastRecord, { exact: true })
      .first()
    await expect(lastRecord).toBeAttached({ timeout: 15_000 })
    await lastRecord.scrollIntoViewIfNeeded()
    await expect(lastRecord).toBeInViewport()
    const pagination = page.getByRole('navigation', {
      name: 'Table pagination',
    })
    await pagination.scrollIntoViewIfNeeded()
    await expect(pagination).toBeInViewport()
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth)
    ).toBeLessThanOrEqual(390)
  })
}

test('keys loading on a short phone keep the search controls reachable', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  let finishLoading = () => {}
  const responseReady = new Promise<void>((resolve) => {
    finishLoading = resolve
  })
  await page.route('**/api/token/?*', async (route) => {
    await responseReady
    await route.fallback()
  })
  try {
    await page.goto('/keys')
    await expect(
      page.getByRole('region', { name: 'Access overview' })
    ).toHaveAttribute('aria-busy', 'true')
    const search = page.getByRole('textbox', {
      name: 'Filter by name',
      exact: true,
    })
    await search.scrollIntoViewIfNeeded()
    await expect(search).toBeInViewport()
    finishLoading()
    await expect(page.getByText(keys[0].name, { exact: true })).toBeAttached()
  } finally {
    finishLoading()
  }
})

test('a failed keys request on a phone shows a reachable retry that restores the list', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  let failing = true
  await page.route('**/api/token/?*', async (route) => {
    if (failing) {
      await route.fulfill({
        json: { success: false, message: 'Fixture service unavailable' },
      })
    } else {
      await route.fallback()
    }
  })
  await page.goto('/keys')
  const error = page
    .getByRole('alert')
    .filter({ hasText: 'Failed to load API keys' })
  // Production queries retry before exposing the recoverable error state.
  await expect(error).toBeVisible({ timeout: 30_000 })
  const errorPanel = page.locator('[data-slot="empty"]').filter({ has: error })
  const retry = errorPanel.getByRole('button', { name: 'Retry', exact: true })
  await retry.scrollIntoViewIfNeeded()
  await expect(retry).toBeInViewport()
  failing = false
  await retry.click()
  const firstKey = page.getByText(keys[0].name, { exact: true })
  await firstKey.scrollIntoViewIfNeeded()
  await expect(firstKey).toBeInViewport()
})

test('an empty filtered keys list on a phone keeps its message and reset search reachable', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/keys')
  const search = page.getByRole('textbox', {
    name: 'Filter by name',
    exact: true,
  })
  await search.fill('No matching credential')
  const empty = page.getByText('No API Keys Found', { exact: true })
  await empty.scrollIntoViewIfNeeded()
  await expect(empty).toBeInViewport()
  await search.fill('')
  const firstKey = page.getByText(keys[0].name, { exact: true })
  await firstKey.scrollIntoViewIfNeeded()
  await expect(firstKey).toBeInViewport()
})

test('large density on a small desktop keeps the keys list and paging controls usable', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1024, height: 768 })
  await page.goto('/keys')
  await page.getByRole('button', { name: 'Open theme settings' }).click()
  await page
    .getByRole('radiogroup', { name: 'Select interface density' })
    .getByRole('radio', { name: 'Super Large', exact: true })
    .click()
  await page.keyboard.press('Escape')
  const lastKey = page.getByText('Application key 20', { exact: true })
  await lastKey.scrollIntoViewIfNeeded()
  await expect(lastKey).toBeInViewport()
  const next = page.getByRole('button', {
    name: 'Go to next page',
    exact: true,
  })
  await next.click()
  const nextKey = page.getByText('Application key 24', { exact: true })
  await nextKey.scrollIntoViewIfNeeded()
  await expect(nextKey).toBeInViewport()
})

test('the mobile navigation can reach administration and return to the selected page', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/keys')
  await page
    .getByRole('button', { name: 'Toggle navigation menu', exact: true })
    .click()
  const sidebar = page.getByRole('dialog', { name: 'Console', exact: true })
  const usersLink = sidebar.getByRole('link', { name: 'Users', exact: true })
  await usersLink.scrollIntoViewIfNeeded()
  await expect(usersLink).toBeInViewport()
  await usersLink.click()
  await expect(sidebar).not.toBeVisible()
  await expect(page).toHaveURL(/\/users/)
  await expect(
    page.getByRole('heading', { name: 'Users', exact: true })
  ).toBeVisible()
})

test('a phone shows the first credential immediately and keeps its status readable beside a long name', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 664 })
  await page.goto('/keys')
  const firstKey = page.getByText(keys[0].name, { exact: true })
  await expect.soft(firstKey).toBeInViewport()
  const status = page.getByText('Enabled', { exact: true }).first()
  const statusWidth = await status.evaluate((element) => ({
    available: element.clientWidth,
    needed: element.scrollWidth,
  }))
  expect(statusWidth.available).toBeGreaterThanOrEqual(statusWidth.needed)
})

test('a long model name leaves the tool strategy confirmation and cancel button reachable on a phone', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 })
  const model = `text-model-${'a'.repeat(180)}`
  const changes: string[] = []
  await page.route('**/api/channel/capabilities', async (route) => {
    await route.fulfill({
      json: {
        success: true,
        data: {
          settings: {
            enabled: true,
            probes_enabled: false,
            daily_tokens: 0,
            channel_daily_tokens: 0,
          },
          used_today: 0,
          profiles: [
            {
              id: 1,
              channel_id: 5,
              channel_name: 'Mobile',
              model,
              upstream_model: model,
              config_version: 1,
              protocol: 'chat',
              strategy: 'auto',
              state: 'unknown',
              samples: 0,
              anomalies: 0,
              unknown_samples: 0,
              consecutive: 0,
              probe_count: 0,
              probe_tokens: 0,
              reserve_tokens: 0,
              quality: { reasoning_only: 2 },
              recall_guard_tokens: 8192,
              recall_guard_until: 4000000000,
            },
          ],
        },
      },
    })
  })
  await page.route('**/api/channel/capabilities/tools/5', async (route) => {
    if (route.request().method() !== 'GET') {
      changes.push(route.request().method())
    }
    await route.fulfill({
      json: {
        success: true,
        data: {
          enabled: true,
          passthrough: false,
          strategies: [
            {
              cache_key: 'a'.repeat(64),
              channel_id: 5,
              upstream_model: model,
              upstream_protocol: 'gemini',
              context_floor: 8192,
              stream: true,
              strategy: 'repair',
              failures: 2,
              last_failure: 'missing_required',
              locked: true,
            },
            {
              cache_key: 'b'.repeat(64),
              channel_id: 5,
              upstream_model: model,
              upstream_protocol: 'gemini',
              context_floor: 0,
              stream: false,
              strategy: 'native',
              failures: 1,
              last_failure: 'missing_required',
              locked: false,
              expires_at: 4000000000,
              forced_trial_strategy: 'prompt',
              forced_trial_until: 3000000000,
            },
          ],
        },
      },
    })
  })
  await page.goto('/channels/capabilities')
  await page.getByRole('button', { name: 'Details' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText(/Lowest threshold/)).toBeVisible()
  await dialog.getByRole('button', { name: 'Channel tool strategies' }).click()
  await expect(
    dialog.getByText(/Required calls without strict mode/)
  ).toBeVisible()
  expect(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
    true
  )
  const manage = dialog.getByRole('button', { name: /Manage strategy.*aaaa/ })
  await manage.click()
  const confirm = page.getByRole('alertdialog')
  await expect(
    confirm.getByRole('combobox', { name: 'Tool strategy' })
  ).toBeInViewport()
  await expect(confirm.getByRole('button', { name: 'Cancel' })).toBeInViewport()
  expect(await confirm.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
    true
  )
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  await expect(manage).toBeVisible()
  expect(changes).toEqual([])
})
