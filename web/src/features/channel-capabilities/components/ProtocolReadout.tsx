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
import { useTranslation } from 'react-i18next'

import { formatTimestampToDate } from '@/lib/format'

import {
  automaticProtocolNotice,
  protocolSourceLabel,
  upstreamLabel,
} from '../labels'
import { protocolNames, type Profile } from '../types'

export function ProtocolReadout(props: { profile: Profile; manual?: boolean }) {
  const { t } = useTranslation()
  const selection = props.profile.protocol_selection
  if (!selection) return null

  const unsupported = selection.status === 'unsupported'
  const manualFallback = props.manual && selection.status === 'unknown'
  const possibleDiagnostic =
    props.manual &&
    selection.status === 'ready' &&
    (props.profile.strategy === 'monitor' ||
      props.profile.strategy === 'auto') &&
    (props.profile.probe_misses ?? 0) === 0 &&
    selection.probe_ingress &&
    selection.probe_ingress !== props.profile.protocol
  return (
    <section className='mb-4 space-y-2 text-xs'>
      <dl className='text-foreground [&>dt]:text-muted-foreground grid grid-cols-2 gap-x-3 gap-y-1.5 tabular-nums'>
        <dt>{t('Client protocol')}</dt>
        <dd>{protocolNames[props.profile.protocol]}</dd>
        {selection.probe_ingress && (
          <>
            <dt>{t('Observed ingress protocol')}</dt>
            <dd>{protocolNames[selection.probe_ingress] ?? t('Unknown')}</dd>
          </>
        )}
        <dt>{t('Upstream protocol')}</dt>
        <dd>
          {upstreamLabel(t, selection)}
          {unsupported && selection.upstream_protocol && (
            <> · {protocolNames[selection.upstream_protocol]}</>
          )}
          {unsupported && !!selection.unsupported_at && (
            <> · {formatTimestampToDate(selection.unsupported_at)}</>
          )}
        </dd>
        {selection.source && (
          <>
            <dt>{t('Protocol source')}</dt>
            <dd>{protocolSourceLabel(t, selection.source)}</dd>
          </>
        )}
        {selection.status === 'ready' && !!selection.succeeded_at && (
          <>
            <dt>{t('Successful response')}</dt>
            <dd>{formatTimestampToDate(selection.succeeded_at)}</dd>
          </>
        )}
      </dl>
      {unsupported && !props.manual && (
        <p className='text-destructive'>
          {t(
            'A successful response on a compatible protocol is required before probing can resume.'
          )}
        </p>
      )}
      {manualFallback && (
        <p>
          {t(
            'No compatible response has been observed. This manual probe will use the configured route without trying other protocols on failure.'
          )}
        </p>
      )}
      {!manualFallback && !unsupported && (
        <p className='text-muted-foreground'>
          {props.manual
            ? t(
                'The scheduler checks protocol compatibility again before sending a probe.'
              )
            : automaticProtocolNotice(t)}{' '}
          {t('Errors never trigger paid retries on another protocol.')}
        </p>
      )}
      {possibleDiagnostic && (
        <p>
          {t(
            'If this probe requires a different upstream protocol, the result is for diagnostics only and does not change protection thresholds.'
          )}
        </p>
      )}
    </section>
  )
}
