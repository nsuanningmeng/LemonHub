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
import { isAxiosError } from 'axios'
import { Copy } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { riskGet } from '../api'
import type { RiskEvent } from '../types'
import { storageSize } from './labels'

type EvidencePage = { text: string; next: number; total: number }

// Evidence lives only in this mounted view. It must never enter the shared
// query cache, the URL, an error report or an audit payload.
function EvidenceReader(props: { event: RiskEvent }) {
  const { t } = useTranslation()
  const item = props.event
  const path = `/events/${item.id}/evidence`
  const [positions, setPositions] = useState([0])
  const [page, setPage] = useState<EvidencePage>()
  const [failed, setFailed] = useState(false)
  const [copying, setCopying] = useState(false)
  const pendingCopy = useRef<AbortController | null>(null)
  const [needle, setNeedle] = useState('')
  const offset = positions.at(-1) ?? 0

  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    setFailed(false)
    setPage(undefined)
    void riskGet<EvidencePage>(
      path,
      { site_id: item.site_id, offset, limit: 65536 },
      signal
    )
      .then((value) => {
        if (!signal.aborted) setPage(value)
      })
      .catch(() => {
        if (!signal.aborted) setFailed(true)
      })
    return () => controller.abort()
  }, [item.site_id, path, offset])

  useLayoutEffect(
    () => () => {
      pendingCopy.current?.abort()
      pendingCopy.current = null
    },
    []
  )

  const copy = async () => {
    if (pendingCopy.current) return
    const controller = new AbortController()
    pendingCopy.current = controller
    const timeout = window.setTimeout(() => controller.abort(), 30000)
    setCopying(true)
    try {
      const text = await riskGet<string>(
        path,
        { site_id: item.site_id, copy: 1 },
        controller.signal
      )
      // A close, account switch or revoked grant can race a completed read.
      controller.signal.throwIfAborted()
      if (typeof text !== 'string') throw new Error('invalid evidence')
      await navigator.clipboard.writeText(text)
      if (!controller.signal.aborted) toast.success(t('Copied'))
    } catch (error) {
      if (pendingCopy.current !== controller) return
      if (
        isAxiosError(error) &&
        [401, 403].includes(error.response?.status ?? 0)
      ) {
        setPage(undefined)
        setFailed(true)
      }
      toast.error(t('Copy failed'))
    } finally {
      window.clearTimeout(timeout)
      if (pendingCopy.current === controller) {
        pendingCopy.current = null
        setCopying(false)
      }
    }
  }

  if (failed) {
    return (
      <p role='alert' className='text-destructive'>
        {t('Unable to load evidence. Check access or retention.')}
      </p>
    )
  }
  if (!page) return <p role='status'>{t('Loading...')}</p>
  const match = needle ? page.text.indexOf(needle) : -1

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex items-center gap-2'>
          <Input
            type='search'
            className='max-w-56'
            maxLength={200}
            aria-label={t('Find in this section')}
            placeholder={t('Find in this section')}
            value={needle}
            onChange={(e) => setNeedle(e.target.value)}
          />
          {needle && match === -1 && (
            <span role='status' className='text-muted-foreground text-xs'>
              {t('No match')}
            </span>
          )}
        </div>
        <Button
          variant='outline'
          size='sm'
          disabled={copying}
          onClick={() => void copy()}
        >
          <Copy aria-hidden />
          {t('Copy full request')}
        </Button>
      </div>
      <pre
        tabIndex={0}
        aria-label={t('Request text')}
        className='bg-muted/60 max-h-80 overflow-y-auto rounded-lg border p-3 font-mono text-xs leading-relaxed wrap-anywhere whitespace-pre-wrap'
      >
        {match < 0 ? (
          page.text
        ) : (
          <>
            {page.text.slice(0, match)}
            <mark
              ref={(el) => {
                el?.scrollIntoView({ block: 'nearest' })
              }}
            >
              {needle}
            </mark>
            {page.text.slice(match + needle.length)}
          </>
        )}
      </pre>
      {(offset > 0 || page.next < page.total) && (
        <div className='flex flex-wrap items-center justify-end gap-2 text-xs'>
          <span className='text-muted-foreground me-auto'>
            {offset + 1}–{page.next} / {page.total} B
          </span>
          <Button
            variant='outline'
            size='sm'
            disabled={positions.length === 1}
            onClick={() => setPositions(positions.slice(0, -1))}
          >
            {t('Previous section')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            disabled={page.next >= page.total || page.next <= offset}
            onClick={() => setPositions([...positions, page.next])}
          >
            {t('Next section')}
          </Button>
        </div>
      )}
    </div>
  )
}

export function Evidence(props: { event: RiskEvent; allowed: boolean }) {
  const { t } = useTranslation()
  const item = props.event
  const [expanded, setExpanded] = useState(true)
  let content = <p>{t('No evidence retained')}</p>
  if (!props.allowed) {
    content = <p>{t('You do not have permission to view evidence.')}</p>
  } else if (item.evidence_status === 'expired') {
    content = <p>{t('Evidence has been deleted')}</p>
  } else if (item.evidence_status === 'missing') {
    content = (
      <p className='text-destructive'>
        {t('Evidence not saved')} · {item.evidence_reason}
      </p>
    )
  } else if (item.evidence_status === 'saved') {
    content = <EvidenceReader key={`${item.site_id}:${item.id}`} event={item} />
  }
  return (
    <details
      open={expanded}
      onToggle={(e) => setExpanded(e.currentTarget.open)}
    >
      <summary className='mb-2 cursor-pointer font-medium'>
        {t('Current user request')}
        {props.allowed && item.evidence_bytes > 0 && (
          <span className='text-muted-foreground ms-2 text-xs font-normal'>
            {storageSize(item.evidence_bytes)}
          </span>
        )}
      </summary>
      {expanded && content}
    </details>
  )
}
