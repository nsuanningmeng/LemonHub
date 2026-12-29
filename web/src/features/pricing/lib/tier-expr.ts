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
import {
  BILLING_CACHE_VAR_MAP,
  parsePricingExpression,
  type PricingNode,
} from './billing-expr'
import { resolveBillingTimeZone } from './billing-time'
import type { CachePricingMode } from './cache-pricing'
import { evaluatePricingAst, type PricingFunction } from './pricing-evaluator'

export type TierConditionInput = {
  var: 'p' | 'c' | 'len'
  op: '<' | '<=' | '>' | '>='
  value: number | string
}

export type VisualTier = {
  label: string
  conditions: TierConditionInput[]
  input_unit_cost: number
  output_unit_cost: number
  cache_mode?: CachePricingMode
  cache_read_unit_cost?: number
  cache_create_unit_cost?: number
  cache_create_1h_unit_cost?: number
  cache_create_12h_unit_cost?: number
  image_unit_cost?: number
  image_output_unit_cost?: number
  audio_input_unit_cost?: number
  audio_output_unit_cost?: number
  [field: string]: unknown
}

export type VisualConfig = {
  tiers: VisualTier[]
}

export function normalizeVisualTier(
  tier: Partial<VisualTier> = {}
): VisualTier {
  return {
    label: tier.label ?? '',
    input_unit_cost: Number(tier.input_unit_cost) || 0,
    output_unit_cost: Number(tier.output_unit_cost) || 0,
    conditions: Array.isArray(tier.conditions) ? tier.conditions : [],
    ...tier,
    cache_read_unit_cost: Number(tier.cache_read_unit_cost) || 0,
    cache_create_unit_cost: Number(tier.cache_create_unit_cost) || 0,
    cache_create_1h_unit_cost: Number(tier.cache_create_1h_unit_cost) || 0,
    cache_create_12h_unit_cost:
      tier.cache_create_12h_unit_cost == null
        ? undefined
        : Number(tier.cache_create_12h_unit_cost) || 0,
    image_unit_cost: Number(tier.image_unit_cost) || 0,
    image_output_unit_cost: Number(tier.image_output_unit_cost) || 0,
    audio_input_unit_cost: Number(tier.audio_input_unit_cost) || 0,
    audio_output_unit_cost: Number(tier.audio_output_unit_cost) || 0,
  }
}

export function createDefaultVisualConfig(): VisualConfig {
  return {
    tiers: [
      normalizeVisualTier({
        conditions: [],
        input_unit_cost: 0,
        output_unit_cost: 0,
        label: 'base',
      }),
    ],
  }
}

export function normalizeVisualConfig(
  config: VisualConfig | null | undefined
): VisualConfig {
  if (!config || !Array.isArray(config.tiers) || config.tiers.length === 0) {
    return createDefaultVisualConfig()
  }
  return {
    ...config,
    tiers: config.tiers.map((tier) => normalizeVisualTier(tier)),
  }
}

function buildConditionStr(conditions: TierConditionInput[]): string {
  if (!conditions || conditions.length === 0) return ''
  return conditions
    .filter((c) => c.var && c.op && c.value != null && c.value !== '')
    .map((c) => `${c.var} ${c.op} ${c.value}`)
    .join(' && ')
}

function buildTierBodyExpr(tier: VisualTier): string {
  const parts: string[] = []
  const ic = Number(tier.input_unit_cost) || 0
  const oc = Number(tier.output_unit_cost) || 0
  parts.push(`p * ${ic}`)
  parts.push(`c * ${oc}`)
  for (const cv of BILLING_CACHE_VAR_MAP) {
    const v = Number((tier as Record<string, unknown>)[cv.field]) || 0
    if (
      v !== 0 ||
      (cv.exprVar === 'cc12h' && tier.cache_create_12h_unit_cost != null)
    ) {
      parts.push(`${cv.exprVar} * ${v}`)
    }
  }
  return parts.join(' + ')
}

export function generateExprFromVisualConfig(
  config: VisualConfig | null | undefined
): string {
  if (!config || !config.tiers || config.tiers.length === 0) {
    return 'p * 0 + c * 0'
  }
  const tiers = config.tiers

  if (tiers.length === 1) {
    const tier = tiers[0]
    const label = tier.label || 'default'
    const body = `tier("${label}", ${buildTierBodyExpr(tier)})`
    const cond = buildConditionStr(tier.conditions)
    if (cond) {
      return `${cond} ? ${body} : p * 0 + c * 0`
    }
    return body
  }

  const parts: string[] = []
  for (let i = 0; i < tiers.length; i++) {
    const tier = tiers[i]
    const label = tier.label || `tier_${i + 1}`
    const body = `tier("${label}", ${buildTierBodyExpr(tier)})`
    const cond = buildConditionStr(tier.conditions)

    if (i < tiers.length - 1 && cond) {
      parts.push(`${cond} ? ${body}`)
    } else {
      parts.push(body)
    }
  }
  return parts.join(' : ')
}

export function tryParseVisualConfig(
  exprStr: string | null | undefined
): VisualConfig | null {
  if (!exprStr) return null
  try {
    let body = exprStr
    const versionMatch = body.match(/^v\d+:([\s\S]*)$/)
    if (versionMatch) body = versionMatch[1]
    const cacheVarNames = BILLING_CACHE_VAR_MAP.map((cv) => cv.exprVar)
    const optCacheStr = cacheVarNames
      .map((v) => `(?:\\s*\\+\\s*${v}\\s*\\*\\s*([\\d.eE+-]+))?`)
      .join('')

    const bodyPat = `p\\s*\\*\\s*([\\d.eE+-]+)\\s*\\+\\s*c\\s*\\*\\s*([\\d.eE+-]+)${optCacheStr}`

    const singleRe = new RegExp(`^tier\\("([^"]*)",\\s*${bodyPat}\\)$`)
    const simple = body.match(singleRe)
    if (simple) {
      const tier: Record<string, unknown> = {
        conditions: [],
        input_unit_cost: Number(simple[2]),
        output_unit_cost: Number(simple[3]),
        label: simple[1],
      }
      BILLING_CACHE_VAR_MAP.forEach((cv, i) => {
        const val = simple[4 + i]
        if (val != null) tier[cv.field] = Number(val)
      })
      const config = normalizeVisualConfig({
        tiers: [normalizeVisualTier(tier as Partial<VisualTier>)],
      })
      // A zero coefficient can opt out of fallback pricing. Keep the raw
      // editor when the visual form cannot preserve the complete expression.
      if (
        generateExprFromVisualConfig(config).replaceAll(/\s+/g, '') !==
        body.replaceAll(/\s+/g, '')
      ) {
        return null
      }
      return config
    }

    const condGroup =
      `((?:(?:p|c|len)\\s*(?:<|<=|>|>=)\\s*[\\d.eE+]+)` +
      `(?:\\s*&&\\s*(?:p|c|len)\\s*(?:<|<=|>|>=)\\s*[\\d.eE+]+)*)`
    const tierRe = new RegExp(
      `(?:${condGroup}\\s*\\?\\s*)?tier\\("([^"]*)",\\s*${bodyPat}\\)`,
      'g'
    )
    const tiers: VisualTier[] = []
    let match: RegExpExecArray | null
    while ((match = tierRe.exec(body)) !== null) {
      const condStr = match[1] || ''
      const conditions: TierConditionInput[] = []
      if (condStr) {
        for (const cp of condStr.split(/\s*&&\s*/)) {
          const cm = cp.trim().match(/^(p|c|len)\s*(<|<=|>|>=)\s*([\d.eE+]+)$/)
          if (cm) {
            conditions.push({
              var: cm[1] as TierConditionInput['var'],
              op: cm[2] as TierConditionInput['op'],
              value: Number(cm[3]),
            })
          }
        }
      }
      const tier: Record<string, unknown> = {
        conditions,
        input_unit_cost: Number(match[3]),
        output_unit_cost: Number(match[4]),
        label: match[2],
      }
      const m = match
      BILLING_CACHE_VAR_MAP.forEach((cv, i) => {
        const val = m[5 + i]
        if (val != null) tier[cv.field] = Number(val)
      })
      tiers.push(normalizeVisualTier(tier as Partial<VisualTier>))
    }
    if (tiers.length === 0) return null

    const cfg = normalizeVisualConfig({ tiers })
    const regenerated = generateExprFromVisualConfig(cfg)
    if (regenerated.replaceAll(/\s+/g, '') !== body.replaceAll(/\s+/g, '')) {
      return null
    }
    return cfg
  } catch {
    return null
  }
}

// ---------------------------------------------------------------------------
// Local cost evaluator (for the estimator preview)
// ---------------------------------------------------------------------------

const ESTIMATOR_VARS = [
  { var: 'cr', stateKey: 'cacheReadTokens' },
  { var: 'cc', stateKey: 'cacheCreateTokens' },
  { var: 'cc1h', stateKey: 'cacheCreate1hTokens' },
  { var: 'cc12h', stateKey: 'cacheCreate12hTokens' },
  { var: 'img', stateKey: 'imageTokens' },
  { var: 'img_o', stateKey: 'imageOutputTokens' },
  { var: 'ai', stateKey: 'audioInputTokens' },
  { var: 'ao', stateKey: 'audioOutputTokens' },
] as const

export type ExtraTokenValues = Record<
  (typeof ESTIMATOR_VARS)[number]['stateKey'],
  number
>

export type EvalResult = {
  cost: number
  matchedTier: string
  error: string | null
}

type LocalTimeParts = {
  hour: number
  minute: number
  weekday: number
  month: number
  day: number
}

function createLocalTimeFunctions(
  now: Date
): Record<keyof LocalTimeParts, (timezone: string) => number> {
  const cache = new Map<string, LocalTimeParts>()
  const getParts = (timezone: string): LocalTimeParts => {
    const resolved = resolveBillingTimeZone(timezone)
    if (resolved.kind === 'unsupported') {
      if (resolved.reason !== 'server-local') {
        throw new Error(
          'This time zone cannot be estimated reliably in this browser.'
        )
      }
      throw new Error(
        'Server-local time cannot be estimated in the browser. Use an IANA time zone.'
      )
    }
    const timeZone = resolved.timeZone
    const cached = cache.get(timeZone)
    if (cached) return cached

    const options: Intl.DateTimeFormatOptions = {
      timeZone,
      calendar: 'gregory',
      numberingSystem: 'latn',
      hourCycle: 'h23',
      hour: 'numeric',
      minute: 'numeric',
      weekday: 'short',
      month: 'numeric',
      day: 'numeric',
    }
    const formatter = new Intl.DateTimeFormat('en-US', options)
    const parts = Object.fromEntries(
      formatter.formatToParts(now).map((part) => [part.type, part.value])
    )
    const result = {
      hour: Number(parts.hour),
      minute: Number(parts.minute),
      weekday: ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].indexOf(
        parts.weekday
      ),
      month: Number(parts.month),
      day: Number(parts.day),
    }
    cache.set(timeZone, result)
    return result
  }
  return {
    hour: (timezone: string): number => getParts(timezone).hour,
    minute: (timezone: string): number => getParts(timezone).minute,
    weekday: (timezone: string): number => getParts(timezone).weekday,
    month: (timezone: string): number => getParts(timezone).month,
    day: (timezone: string): number => getParts(timezone).day,
  }
}

export function evalExprLocally(
  exprStr: string,
  promptTokens: number,
  completionTokens: number,
  extraTokenValues: ExtraTokenValues
): EvalResult {
  try {
    if (!exprStr || !exprStr.trim()) {
      return { cost: 0, matchedTier: '', error: null }
    }
    const ast = parsePricingExpression(exprStr)
    const usedVars = new Set<string>()
    const pending: PricingNode[] = [ast]
    while (pending.length > 0) {
      const node = pending.pop()
      if (!node) break
      if (node.kind === 'variable') usedVars.add(node.name)
      if (node.kind === 'call') pending.push(...node.args)
      if (node.kind === 'unary') pending.push(node.value)
      if (node.kind === 'binary') pending.push(node.left, node.right)
      if (node.kind === 'conditional') {
        pending.push(node.condition, node.yes, node.no)
      }
    }
    let matchedTier = ''
    const cacheReadTokens = extraTokenValues.cacheReadTokens || 0
    let cacheCreateTokens = extraTokenValues.cacheCreateTokens || 0
    const cacheCreate1hTokens = extraTokenValues.cacheCreate1hTokens || 0
    const cacheCreate12hTokens = extraTokenValues.cacheCreate12hTokens || 0
    const len =
      promptTokens +
      cacheReadTokens +
      cacheCreateTokens +
      cacheCreate1hTokens +
      cacheCreate12hTokens
    let pricedPromptTokens = promptTokens
    if (!usedVars.has('cr')) pricedPromptTokens += cacheReadTokens
    if (!usedVars.has('cc1h')) {
      if (usedVars.has('cc')) {
        cacheCreateTokens += cacheCreate1hTokens * (6 / 3.75)
      } else {
        pricedPromptTokens += cacheCreate1hTokens * (6 / 3.75)
      }
    }
    if (!usedVars.has('cc12h')) {
      if (usedVars.has('cc')) cacheCreateTokens += cacheCreate12hTokens * 2
      else pricedPromptTokens += cacheCreate12hTokens * 2
    }
    if (!usedVars.has('cc')) pricedPromptTokens += cacheCreateTokens
    const variables = new Map([
      ['p', pricedPromptTokens],
      ['c', completionTokens],
      ['len', len],
    ])
    for (const field of ESTIMATOR_VARS) {
      variables.set(field.var, extraTokenValues[field.stateKey] || 0)
    }
    variables.set('cc', cacheCreateTokens)
    const functions = new Map<string, PricingFunction>([
      // Like RunExpr with an empty RequestInput. Never inspect browser state.
      [
        'header',
        { parameters: ['string'], result: 'string', evaluate: () => '' },
      ],
      [
        'param',
        { parameters: ['string'], result: 'nil', evaluate: () => null },
      ],
      [
        'has',
        {
          parameters: ['value', 'string'],
          result: 'boolean',
          evaluate: ([source, text]) =>
            source !== null &&
            typeof text === 'string' &&
            text !== '' &&
            String(source).includes(text),
        },
      ],
      [
        'tier',
        {
          parameters: ['string', 'number'],
          evaluate: ([name, value]) => {
            matchedTier = name as string
            return value as number
          },
        },
      ],
    ])
    for (const [name, fn] of Object.entries<(...values: number[]) => number>({
      max: Math.max,
      min: Math.min,
      abs: Math.abs,
      ceil: Math.ceil,
      floor: Math.floor,
    })) {
      functions.set(name, {
        parameters: ['number'],
        variadic: name === 'max' || name === 'min',
        evaluate: (args) => fn(...args.map((value) => value as number)),
      })
    }
    for (const [name, fn] of Object.entries(
      createLocalTimeFunctions(new Date())
    )) {
      functions.set(name, {
        parameters: ['string'],
        evaluate: ([timezone]) => fn(timezone as string),
      })
    }
    const cost = evaluatePricingAst(ast, {
      variables,
      functions,
    })
    return { cost, matchedTier, error: null }
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e)
    return { cost: 0, matchedTier: '', error: message }
  }
}

export function exprUsesExtraVars(exprStr: string): boolean {
  if (!exprStr) return false
  const varNames = ESTIMATOR_VARS.map((f) => f.var).join('|')
  return new RegExp(`\\b(${varNames})\\b`).test(exprStr)
}

export const ESTIMATOR_EXTRA_FIELDS = ESTIMATOR_VARS
