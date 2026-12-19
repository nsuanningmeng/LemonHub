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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

type FieldProps<T> = {
  label: string
  value: T
  onChange: (value: T) => void
  disabled?: boolean
  className?: string
}

export function Block(props: {
  title: string
  description?: ReactNode
  children: ReactNode
}) {
  return (
    <section className='bg-card space-y-4 rounded-xl border p-4'>
      <header>
        <h3 className='text-sm font-semibold'>{props.title}</h3>
        {props.description && (
          <div className='text-muted-foreground mt-1 text-xs leading-relaxed'>
            {props.description}
          </div>
        )}
      </header>
      {props.children}
    </section>
  )
}

export function Toggle(props: FieldProps<boolean> & { describedBy?: string }) {
  return (
    <label
      className={cn(
        'flex min-h-8 items-center justify-between gap-2 text-sm',
        props.className
      )}
    >
      {props.label}
      <Switch
        aria-describedby={props.describedBy}
        checked={props.value}
        disabled={props.disabled}
        onCheckedChange={props.onChange}
      />
    </label>
  )
}

export function Choice<T extends string>(
  props: FieldProps<T> & { options: [T, string][] }
) {
  return (
    <label
      className={cn(
        'grid min-w-0 gap-1.5 text-xs font-medium',
        props.className
      )}
    >
      {props.label}
      <NativeSelect
        className='w-full'
        disabled={props.disabled}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value as T)}
      >
        {props.options.map(([id, name]) => (
          <option key={id} value={id}>
            {name}
          </option>
        ))}
      </NativeSelect>
    </label>
  )
}

export function TextField(
  props: FieldProps<string> & {
    multiline?: boolean
    placeholder?: string
    secret?: boolean
  }
) {
  const input = {
    value: props.value,
    placeholder: props.placeholder,
    disabled: props.disabled,
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
      props.onChange(e.target.value),
  }
  return (
    <label
      className={cn(
        'grid min-w-0 gap-1.5 text-xs font-medium',
        props.className
      )}
    >
      {props.label}
      {props.multiline ? (
        <Textarea {...input} rows={3} />
      ) : (
        <Input
          {...input}
          type={props.secret ? 'password' : 'text'}
          autoComplete={props.secret ? 'new-password' : 'off'}
        />
      )}
    </label>
  )
}

export function NumberField(
  props: FieldProps<number> & { min?: number; max?: number; step?: number }
) {
  return (
    <label
      className={cn(
        'grid min-w-0 gap-1.5 text-xs font-medium',
        props.className
      )}
    >
      {props.label}
      <Input
        type='number'
        min={props.min ?? 1}
        max={props.max}
        step={props.step}
        value={Number.isFinite(props.value) ? props.value : ''}
        disabled={props.disabled}
        onChange={(e) => props.onChange(e.target.valueAsNumber)}
      />
    </label>
  )
}

export function QueryError(props: { error: Error | null; retry?: () => void }) {
  const { t } = useTranslation()
  if (!props.error) return null
  return (
    <div role='alert' className='text-destructive space-x-2 text-sm'>
      <span>{props.error.message || t('Request failed')}</span>
      {props.retry && (
        <button className='underline' type='button' onClick={props.retry}>
          {t('Retry')}
        </button>
      )}
    </div>
  )
}

export function Metadata(props: { value: unknown }) {
  return (
    <pre className='bg-muted/50 max-h-72 overflow-auto rounded-lg p-3 font-mono text-xs wrap-anywhere whitespace-pre-wrap'>
      {JSON.stringify(props.value, null, 2)}
    </pre>
  )
}
