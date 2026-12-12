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
import { Check, X } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  ACCOUNT_PASSWORD_MAX_LENGTH,
  ACCOUNT_PASSWORD_MIN_LENGTH,
} from '@/lib/password-policy'
import { cn } from '@/lib/utils'

import {
  evaluatePasswordStrength,
  getPasswordConfirmationState,
  type PasswordStrengthRuleId,
} from './password-strength-utils'

const RULE_LABELS: Record<PasswordStrengthRuleId, string> = {
  length: '8–20 characters',
  long: '15 or more characters',
  case: 'Uppercase and lowercase letters',
  digit: 'A number',
  symbol: 'A symbol',
}

type PasswordStrengthProps = {
  value: string
  id: string
  quietWhenEmpty?: boolean
  setup?: boolean
}

export function PasswordStrength(props: PasswordStrengthProps) {
  const { t } = useTranslation()
  const strength = useMemo(
    () => evaluatePasswordStrength(props.value, props.setup),
    [props.value, props.setup]
  )
  if (!props.value && props.quietWhenEmpty) return null

  let requirement = props.setup
    ? t('Must be at least 8 characters')
    : t(RULE_LABELS.length)
  if (strength.lengthState === 'too-short') {
    requirement = t('Characters needed: {{count}}', {
      count: ACCOUNT_PASSWORD_MIN_LENGTH - strength.characterCount,
    })
  } else if (strength.lengthState === 'too-long') {
    requirement = t('Characters over limit: {{count}}', {
      count: strength.characterCount - ACCOUNT_PASSWORD_MAX_LENGTH,
    })
  } else if (strength.lengthState === 'too-many-bytes') {
    requirement = t('Password must not exceed 72 UTF-8 bytes')
  } else if (strength.meetsRequirements) {
    requirement = t('Password requirements met')
  }

  return (
    <section
      id={props.id}
      className='text-muted-foreground grid min-w-0 gap-1 text-xs'
    >
      <meter
        className='w-full'
        aria-label={t('Password strength')}
        aria-valuetext={t(strength.labelKey)}
        min={0}
        max={4}
        low={2}
        high={3}
        optimum={4}
        value={strength.score}
      />
      <p
        role='status'
        className={cn(
          props.value && !strength.meetsRequirements && 'text-destructive'
        )}
      >
        {props.value &&
          t('Password strength: {{strength}}.', {
            strength: t(strength.labelKey),
          })}{' '}
        {requirement}
        {strength.guessable && <> {t('Easy to guess')}</>}
      </p>
      {props.value && (
        <details>
          <summary className='cursor-pointer'>
            {t('For a stronger password')}
          </summary>
          <ul className='mt-1 grid gap-1'>
            {strength.rules
              .filter((rule) => rule.id !== 'length')
              .map((rule) => (
                <li key={rule.id} className='flex items-center gap-1'>
                  {rule.met ? (
                    <Check aria-hidden='true' className='size-3' />
                  ) : (
                    <X aria-hidden='true' className='size-3' />
                  )}
                  {t(RULE_LABELS[rule.id])}
                  <small className='sr-only'>
                    {rule.met ? t('Met') : t('Not met')}
                  </small>
                </li>
              ))}
          </ul>
        </details>
      )}
    </section>
  )
}

type PasswordConfirmationStatusProps = {
  password: string
  confirmation: string
  // The confirmation field already shows its own validation error, which
  // reports the mismatch after a submit; the live line then stays quiet.
  hasFieldError?: boolean
  className?: string
  id?: string
}

export function PasswordConfirmationStatus(
  props: PasswordConfirmationStatusProps
) {
  const { t } = useTranslation()
  let state = getPasswordConfirmationState(props.password, props.confirmation)
  if (props.hasFieldError) state = 'empty'

  const matches = state === 'match'
  let label = ''
  if (state !== 'empty') {
    label = matches ? t('Passwords match') : t('Passwords do not match')
  }
  const Icon = matches ? Check : X

  return (
    <p
      id={props.id}
      role='status'
      aria-live='polite'
      aria-atomic='true'
      className={cn(
        state !== 'empty' && 'flex items-center gap-1.5 text-xs',
        matches ? 'text-emerald-700 dark:text-emerald-400' : 'text-destructive',
        props.className
      )}
    >
      {state !== 'empty' && (
        <Icon aria-hidden='true' className='size-3.5' strokeWidth={2.5} />
      )}
      {label}
    </p>
  )
}
