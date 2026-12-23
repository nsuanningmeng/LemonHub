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
export type OnboardingClientId =
  | 'claude-code'
  | 'codex'
  | 'cursor'
  | 'cherry-studio'
  | 'curl'
  | 'python'
  | 'typescript'

export interface OnboardingIntent {
  client: OnboardingClientId
  model?: string
  group?: string
  updatedAt: number
}

const STORAGE_KEY = 'carbon:onboarding-intent'

export function saveOnboardingIntent(
  intent: Omit<OnboardingIntent, 'updatedAt'>
): void {
  if (typeof window === 'undefined') return
  try {
    const payload: OnboardingIntent = {
      ...intent,
      updatedAt: Date.now(),
    }
    window.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(payload))
  } catch {
    // Ignore storage restriction errors in private browsing contexts.
  }
}

export function readOnboardingIntent(): OnboardingIntent | null {
  if (typeof window === 'undefined') return null
  try {
    const raw = window.sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<OnboardingIntent>
    if (!parsed || typeof parsed.client !== 'string') return null
    return {
      client: parsed.client as OnboardingClientId,
      model: typeof parsed.model === 'string' ? parsed.model : undefined,
      group: typeof parsed.group === 'string' ? parsed.group : undefined,
      updatedAt: typeof parsed.updatedAt === 'number' ? parsed.updatedAt : 0,
    }
  } catch {
    return null
  }
}

export function clearOnboardingIntent(): void {
  if (typeof window === 'undefined') return
  try {
    window.sessionStorage.removeItem(STORAGE_KEY)
  } catch {
    // Ignore storage errors.
  }
}

export function resolveTrustedGatewayOrigin(serverAddress?: string): string {
  if (typeof window !== 'undefined' && window.location.origin) {
    return window.location.origin.replace(/\/+$/, '')
  }
  if (serverAddress && /^https?:\/\//i.test(serverAddress)) {
    return serverAddress.trim().replace(/\/+$/, '')
  }
  return 'https://api.example.com'
}

export function buildClientPreviewSnippet(params: {
  client: OnboardingClientId
  origin: string
  model: string
  apiKeyPlaceholder?: string
}): { title: string; language: string; code: string; hintKey: string } {
  const key = params.apiKeyPlaceholder || 'sk-YOUR_LEMONHUB_KEY'
  const baseV1 = `${params.origin}/v1`
  const model = params.model || 'claude-sonnet-4-6'

  switch (params.client) {
    case 'claude-code':
      return {
        title: 'Claude Code CLI',
        language: 'bash',
        hintKey: 'Native Anthropic Messages compatible endpoint',
        code: [
          `export ANTHROPIC_BASE_URL="${params.origin}"`,
          `export ANTHROPIC_AUTH_TOKEN="${key}"`,
          `claude --model ${model}`,
        ].join('\n'),
      }
    case 'codex':
      return {
        title: 'OpenAI Codex CLI',
        language: 'bash',
        hintKey: 'OpenAI Responses & Chat compatible endpoint',
        code: [
          `export OPENAI_BASE_URL="${baseV1}"`,
          `export OPENAI_API_KEY="${key}"`,
          `codex --model ${model}`,
        ].join('\n'),
      }
    case 'cursor':
      return {
        title: 'Cursor IDE',
        language: 'ini',
        hintKey: 'Cursor Settings -> Models -> Override OpenAI Base URL',
        code: [
          `OpenAI Base URL = ${baseV1}`,
          `API Key         = ${key}`,
          `Custom Model    = ${model}`,
        ].join('\n'),
      }
    case 'cherry-studio':
      return {
        title: 'Cherry Studio / Chatbox',
        language: 'ini',
        hintKey: 'Provider type: OpenAI Compatible',
        code: [
          `API Host   = ${params.origin}`,
          `API Path   = /v1/chat/completions`,
          `API Key    = ${key}`,
          `Model ID   = ${model}`,
        ].join('\n'),
      }
    case 'python':
      return {
        title: 'Python (OpenAI SDK)',
        language: 'python',
        hintKey: 'Drop-in replacement via base_url',
        code: [
          `from openai import OpenAI`,
          ``,
          `client = OpenAI(base_url="${baseV1}", api_key="${key}")`,
          `resp = client.chat.completions.create(`,
          `    model="${model}",`,
          `    messages=[{"role": "user", "content": "Hello from LemonHub"}],`,
          `)`,
          `print(resp.choices[0].message.content)`,
        ].join('\n'),
      }
    case 'typescript':
      return {
        title: 'TypeScript (OpenAI SDK)',
        language: 'ts',
        hintKey: 'Works in Node.js, Bun, Deno, and Edge runtimes',
        code: [
          `import OpenAI from 'openai'`,
          ``,
          `const client = new OpenAI({ baseURL: '${baseV1}', apiKey: '${key}' })`,
          `const res = await client.chat.completions.create({`,
          `  model: '${model}',`,
          `  messages: [{ role: 'user', content: 'Hello from LemonHub' }],`,
          `})`,
          `console.log(res.choices[0]?.message.content)`,
        ].join('\n'),
      }
    case 'curl':
    default:
      return {
        title: 'cURL HTTP Request',
        language: 'bash',
        hintKey: 'Verify connectivity from any terminal',
        code: [
          `curl -sS "${baseV1}/chat/completions" \\`,
          `  -H "Authorization: Bearer ${key}" \\`,
          `  -H "Content-Type: application/json" \\`,
          `  -d '{"model":"${model}","messages":[{"role":"user","content":"Ping"}]}'`,
        ].join('\n'),
      }
  }
}
