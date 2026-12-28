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
import { render, screen } from '@testing-library/react'
import { I18nextProvider } from 'react-i18next'
import { expect, test } from 'vitest'

import { createLocaleI18n } from '@/i18n/__tests__/helpers'

import { TermsFooter } from '../terms-footer'

test('sign in renders both legal links and the consent sentence in Chinese', async () => {
  const i18n = await createLocaleI18n('zhCN')
  render(
    <I18nextProvider i18n={i18n}>
      <TermsFooter
        status={{ user_agreement_enabled: true, privacy_policy_enabled: true }}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('paragraph')).toHaveTextContent(
    /^点击登录即表示你同意本站的用户协议和隐私政策$/
  )
  expect(screen.getByRole('link', { name: '用户协议' })).toHaveAttribute(
    'href',
    '/user-agreement'
  )
  expect(screen.getByRole('link', { name: '隐私政策' })).toHaveAttribute(
    'href',
    '/privacy-policy'
  )
})

test('sign up places a single legal link inside the Japanese sentence', async () => {
  const i18n = await createLocaleI18n('ja')
  render(
    <I18nextProvider i18n={i18n}>
      <TermsFooter
        variant='sign-up'
        status={{ privacy_policy_enabled: true }}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('link')).toHaveAttribute('href', '/privacy-policy')
  expect(screen.getByRole('paragraph')).toHaveTextContent(
    /^アカウントを作成すると、プライバシーポリシーに同意したものとみなされます$/
  )
})
