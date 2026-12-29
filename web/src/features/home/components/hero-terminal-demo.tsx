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

import { CopyFeedbackButton } from '@/components/carbon'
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
      className='carbon-deck-surface min-w-0 overflow-hidden rounded-lg border shadow-sm'
    >
      <Tabs defaultValue='Chat' className='min-w-0 gap-0'>
        <TabsList
          aria-label={t('API examples')}
          variant='line'
          className='w-full max-w-full justify-start gap-0 overflow-x-auto border-b border-white/12 px-2 py-0 group-data-horizontal/tabs:h-11 sm:px-4'
        >
          {EXAMPLES.map((item) => (
            <TabsTrigger
              key={item.name}
              value={item.name}
              className='h-full flex-none rounded-none px-3 text-[13px] text-white/75 after:inset-x-2 after:bg-(--carbon-signal) group-data-[variant=line]/tabs-list:after:bottom-0 hover:text-white focus-visible:-outline-offset-4 data-active:text-(--carbon-signal) sm:px-4 sm:text-sm dark:text-white/75 dark:hover:text-white dark:data-active:text-(--carbon-signal)'
            >
              {item.name === 'Chat' ? t('Chat') : item.name}
            </TabsTrigger>
          ))}
        </TabsList>
        <div className='flex flex-wrap items-center gap-2 px-4 pt-4 sm:px-6'>
          <label className='flex min-w-0 flex-1 basis-48 flex-wrap items-center gap-2 text-xs text-(--carbon-deck-muted)'>
            {t('Model name')}
            <Input
              className='h-8 min-w-0 flex-1 basis-28 border-white/20 bg-black/30 font-mono text-xs text-white placeholder:text-white/55 focus-visible:border-(--carbon-signal) focus-visible:ring-(--carbon-signal)/50 dark:bg-black/30'
              value={model}
              onChange={(event) => setModel(event.target.value)}
              placeholder='your-model'
              spellCheck={false}
              autoComplete='off'
            />
          </label>
          <CopyFeedbackButton
            value={baseUrl}
            label={t('Base URL')}
            copiedLabel={t('Copied')}
            ariaLabel={t('Copy URL')}
            size='xs'
            variant='deck'
            className='h-8'
          />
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
              className='min-w-0 px-4 pt-3 pb-6 sm:px-6'
            >
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex flex-wrap gap-1 text-xs text-white/75'>
                  <button
                    type='button'
                    className='flex min-h-8 items-center gap-1.5 rounded-md px-2.5 font-medium hover:text-white focus-visible:outline-2 aria-pressed:bg-white/10 aria-pressed:text-(--citrus)'
                    aria-pressed={!response}
                    onClick={() => setResponse(false)}
                  >
                    <Terminal className='size-3.5' aria-hidden='true' />
                    {t('Request')}
                  </button>
                  <button
                    type='button'
                    className='flex min-h-8 items-center gap-1.5 rounded-md px-2.5 font-medium hover:text-white focus-visible:outline-2 aria-pressed:bg-white/10 aria-pressed:text-(--citrus)'
                    aria-pressed={response}
                    onClick={() => setResponse(true)}
                  >
                    <Braces className='size-3.5' aria-hidden='true' />
                    {t('Response')}
                  </button>
                </div>
                <CopyFeedbackButton
                  value={content}
                  label={t('Click to copy')}
                  copiedLabel={t('Copied')}
                  ariaLabel={t('Copy code')}
                  size='xs'
                  variant='deck'
                />
              </div>
              <pre
                tabIndex={0}
                className='mt-3 overflow-auto rounded-md bg-black/35 p-4 font-mono text-xs leading-6 wrap-anywhere whitespace-pre-wrap focus-visible:outline-2 sm:text-[13px]'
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
