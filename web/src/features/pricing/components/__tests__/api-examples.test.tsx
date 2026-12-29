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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'

import { ModelDetailsApi } from '../model-details-api'

const client = new QueryClient()

afterEach(() => {
  client.clear()
})

function renderSample(
  endpoint: string,
  path: string,
  model = 'demo',
  customPath?: string
) {
  client.setQueryData(['status'], { server_address: 'https://gateway.example' })
  render(
    <QueryClientProvider client={client}>
      <TooltipProvider>
        <ModelDetailsApi
          model={{
            id: 1,
            model_name: model,
            quota_type: 0,
            model_ratio: 1,
            completion_ratio: 1,
            enable_groups: ['default'],
            supported_endpoint_types: [endpoint],
            endpoint_overrides: customPath
              ? { [endpoint]: { path: customPath, method: 'POST' } }
              : undefined,
          }}
          endpointMap={{ [endpoint]: { path } }}
        />
      </TooltipProvider>
    </QueryClientProvider>
  )
}

test.each([
  ['gemini', '/v1beta/models/{model}:generateContent', 'contents'],
  ['jina-rerank', '/v1/rerank', 'documents'],
  ['openai-video', '/v1/videos', 'prompt'],
])(
  'the %s sample calls the gateway with the correct request fields in all languages',
  async (endpoint, path, field) => {
    const user = userEvent.setup()
    renderSample(endpoint, path)
    for (const name of ['cURL', 'Python', 'TypeScript', 'JavaScript']) {
      await user.click(screen.getByRole('tab', { name }))
      await user.click(
        screen.getByRole('button', { name: /Copy code|Copied!/ })
      )
      const sample = await navigator.clipboard.readText()
      expect(sample).toContain(
        `https://gateway.example${path.replace('{model}', 'demo')}`
      )
      expect(sample).toContain(field)
      expect(sample).not.toContain('?key=')
      expect(sample).not.toContain('messages')
      if (endpoint === 'jina-rerank') expect(sample).toContain('query')
    }
  }
)

test('copied examples preserve quoted model names in each language', async () => {
  const user = userEvent.setup()
  const model = 'O\'Brien "mini"'
  renderSample('openai', '/v1/chat/completions', model)
  for (const name of ['cURL', 'Python', 'TypeScript', 'JavaScript']) {
    await user.click(screen.getByRole('tab', { name }))
    await user.click(screen.getByRole('button', { name: /Copy code|Copied!/ }))
    expect(await navigator.clipboard.readText()).toContain(
      name === 'cURL' ? "O'\\''Brien" : JSON.stringify(model)
    )
  }
})

test('samples prefer the selected model endpoint over the shared default', async () => {
  const user = userEvent.setup()
  renderSample('openai', '/v1/chat/completions', 'special', '/custom/{model}')
  for (const name of ['cURL', 'Python', 'TypeScript', 'JavaScript']) {
    await user.click(screen.getByRole('tab', { name }))
    await user.click(screen.getByRole('button', { name: /Copy code|Copied!/ }))
    const sample = await navigator.clipboard.readText()
    expect(sample).toContain('https://gateway.example/custom/special')
    expect(sample).not.toContain('/v1/chat/completions')
  }
})
