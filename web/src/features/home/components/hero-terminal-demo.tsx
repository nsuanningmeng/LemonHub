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
import { Braces, Terminal } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Input } from '@/components/ui/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

const message = { role: 'user', content: 'Hello!' }

const EXAMPLES = [
  {
    name: 'Chat',
    path: '/v1/chat/completions',
    headers: ['Authorization: Bearer $LEMONHUB_API_KEY'],
    body: (model: string) => ({ model, messages: [message] }),
    response: {
      choices: [{ message: { role: 'assistant', content: 'Hello!' } }],
    },
  },
  {
    name: 'Responses',
    path: '/v1/responses',
    headers: ['Authorization: Bearer $LEMONHUB_API_KEY'],
    body: (model: string) => ({ model, input: 'Hello!' }),
    response: {
      output: [
        { type: 'message', content: [{ type: 'output_text', text: 'Hello!' }] },
      ],
    },
  },
  {
    name: 'Claude',
    path: '/v1/messages',
    headers: ['x-api-key: $LEMONHUB_API_KEY', 'anthropic-version: 2023-06-01'],
    body: (model: string) => ({ model, max_tokens: 128, messages: [message] }),
    response: { content: [{ type: 'text', text: 'Hello!' }] },
  },
  {
    name: 'Gemini',
    path: '/v1beta/models/{model}:generateContent',
    headers: ['x-goog-api-key: $LEMONHUB_API_KEY'],
    body: (_model: string) => ({ contents: [{ parts: [{ text: 'Hello!' }] }] }),
    response: {
      candidates: [{ content: { role: 'model', parts: [{ text: 'Hello!' }] } }],
    },
  },
] as const

function shellLiteral(value: string) {
  return `'${value.replaceAll("'", "'\\''")}'`
}

export function HeroTerminalDemo(props: { serverUrl?: string }) {
  const { t } = useTranslation()
  const [model, setModel] = useState('')
  const [response, setResponse] = useState(false)
  const modelName = model.trim() || 'your-model'
  const serverUrl = props.serverUrl ?? window.location.origin
  const baseUrl = `${serverUrl}/v1`
  return (
    <section
      aria-label={t('API examples')}
      className='carbon-deck-surface min-w-0 overflow-hidden rounded-2xl border shadow-sm'
    >
      <Tabs defaultValue='Chat' className='min-w-0 gap-0'>
        <TabsList
          aria-label={t('API examples')}
          variant='line'
          className='w-full max-w-full justify-start gap-0 overflow-x-auto border-b border-white/12 px-2 py-0 group-data-horizontal/tabs:h-12 sm:px-4'
        >
          {EXAMPLES.map((item) => (
            <TabsTrigger
              key={item.name}
              value={item.name}
              className='h-full flex-none rounded-none px-2.5 text-[13px] text-white/75 after:inset-x-2 after:bg-(--carbon-signal) group-data-[variant=line]/tabs-list:after:bottom-0 hover:text-white focus-visible:-outline-offset-4 data-active:text-(--carbon-signal) sm:px-4 sm:text-sm dark:text-white/75 dark:hover:text-white dark:data-active:text-(--carbon-signal)'
            >
              {item.name === 'Chat' ? t('Chat') : item.name}
            </TabsTrigger>
          ))}
        </TabsList>
        <div className='flex flex-wrap items-center gap-2 px-4 pt-4 sm:px-6'>
          <label className='flex min-w-0 flex-1 basis-48 flex-wrap items-center gap-2 text-xs text-(--carbon-deck-muted)'>
            {t('Model name')}
            <Input
              className='min-w-0 flex-1 basis-28 border-white/20 bg-black/30 font-mono text-xs text-white placeholder:text-white/55 focus-visible:border-(--carbon-signal) focus-visible:ring-(--carbon-signal)/50 dark:bg-black/30'
              value={model}
              onChange={(event) => setModel(event.target.value)}
              placeholder='your-model'
              spellCheck={false}
              autoComplete='off'
            />
          </label>
          <CopyButton
            value={baseUrl}
            aria-label={t('Copy URL')}
            tooltip={baseUrl}
            size='sm'
            className='h-9 gap-2 text-white/80 hover:bg-white/10 hover:text-white'
          >
            {t('Base URL')}
          </CopyButton>
        </div>
        {EXAMPLES.map((item) => {
          const path = item.path.replace(
            '{model}',
            encodeURIComponent(modelName)
          )
          const fields = Object.entries(item.body(modelName)).map(
            ([key, value]) => `${JSON.stringify(key)}: ${JSON.stringify(value)}`
          )
          const body = `{\n    ${fields.join(',\n    ')}\n  }`
          const command = [
            `curl --globoff -X POST ${shellLiteral(serverUrl + path)}`,
            ...item.headers.map((header) => `  -H "${header}"`),
            '  -H "Content-Type: application/json"',
            `  -d ${shellLiteral(body)}`,
          ].join(' \\\n')
          const content = response
            ? JSON.stringify(item.response, null, 2)
            : command
          return (
            <TabsContent
              value={item.name}
              key={item.name}
              className='min-w-0 px-4 pt-2 pb-6 sm:px-7'
            >
              <div className='flex flex-wrap items-center justify-between gap-1'>
                <div className='flex flex-wrap gap-1 text-sm text-white/75'>
                  <button
                    type='button'
                    className='flex min-h-9 items-center gap-1.5 rounded-md px-1.5 hover:text-white focus-visible:outline-2 aria-pressed:text-(--citrus)'
                    aria-pressed={!response}
                    onClick={() => setResponse(false)}
                  >
                    <Terminal size={14} aria-hidden='true' />
                    {t('Request')}
                  </button>
                  <button
                    type='button'
                    className='flex min-h-9 items-center gap-1.5 rounded-md px-1.5 hover:text-white focus-visible:outline-2 aria-pressed:text-(--citrus)'
                    aria-pressed={response}
                    onClick={() => setResponse(true)}
                  >
                    <Braces size={14} aria-hidden='true' />
                    {t('Response')}
                  </button>
                </div>
                <CopyButton
                  value={content}
                  aria-label={t('Copy code')}
                  className='size-9 hover:bg-white/10 hover:text-white'
                />
              </div>
              <pre
                tabIndex={0}
                className='mt-2 min-h-52 overflow-auto rounded-md font-mono text-[13px] leading-6 wrap-anywhere whitespace-pre-wrap focus-visible:outline-2 sm:text-sm'
                aria-label={response ? t('Response') : t('Request')}
              >
                <code>
                  {response ? (
                    content
                  ) : (
                    <>
                      <span className='text-(--citrus)'>curl</span>
                      {content.slice(4)}
                    </>
                  )}
                </code>
              </pre>
            </TabsContent>
          )
        })}
      </Tabs>
    </section>
  )
}
