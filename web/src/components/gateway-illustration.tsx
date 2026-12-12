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
import Claude from '@lobehub/icons/es/Claude/components/Color'
import DeepSeek from '@lobehub/icons/es/DeepSeek/components/Color'
import Gemini from '@lobehub/icons/es/Gemini/components/Color'
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono'
import { useId } from 'react'

import '@/styles/gateway.css'

const connections = [
  { x: 93, y: 143, icon: OpenAI, d: 'M93 155v57l137 73' },
  { x: 527, y: 143, icon: DeepSeek, d: 'M527 155v57l-137 73' },
  { x: 93, y: 370, icon: Gemini, d: 'M93 383l94-52 117 66' },
  { x: 527, y: 370, icon: Claude, d: 'M527 383l-94-52-117 66' },
]

// One surface in plan view. Flattening just the face keeps the rim and
// the internal segments aligned as the layers separate.
function LemonSlice(props: { paint: string }) {
  return (
    <g strokeLinejoin='round'>
      <path
        d='M-136 0v25a136 73 0 0 0 272 0V0Z'
        fill={props.paint}
        stroke='#946508'
        strokeWidth='1.6'
      />
      {Array.from({ length: 39 }, (_, i) => {
        const angle = ((i + 1) * Math.PI) / 40
        return (
          <path
            key={i}
            d={`M${136 * Math.cos(angle)} ${73 * Math.sin(angle) + 4}v${i % 3 === 0 ? 14 : 6}`}
            stroke='#a87809'
            opacity='.37'
            strokeWidth='1.2'
          />
        )
      })}
      <g transform='scale(1 .537)'>
        <circle r='136' fill='#f5d775' stroke='#986d0c' strokeWidth='2' />
        <circle r='124' fill='#fffbea' stroke='#fff6d1' strokeWidth='5' />
        {Array.from({ length: 9 }, (_, i) => (
          <g key={i} transform={`rotate(${i * 40})`}>
            <path
              d='M-34 -107Q0 -118 34 -107Q40 -105 37 -96L7 -16Q0 -4 -7 -16L-37 -96Q-40 -105 -34 -107Z'
              fill={i % 2 ? '#f9e49e' : '#f6da80'}
              stroke='#e8bf57'
              strokeWidth='2'
            />
            <path
              d='M-25 -99Q-1 -107 17 -103M-27 -89L-15 -53M-8 -95L-5 -74M26 -93L11 -48'
              fill='none'
              stroke='#fff7d5'
              strokeWidth='4'
              strokeLinecap='round'
            />
            {i % 3 === 1 && (
              <path d='M0 -68Q14 -47 2 -44Q-9 -44 0 -68Z' fill='#fffffc' />
            )}
          </g>
        ))}
      </g>
    </g>
  )
}

export function GatewayIllustration(props: { className?: string }) {
  const id = useId()
  const rind = `url(#${id}-rind)`
  return (
    <svg
      aria-hidden='true'
      focusable='false'
      className={props.className}
      viewBox='0 0 620 540'
      fill='none'
    >
      <defs>
        <linearGradient id={`${id}-rind`}>
          <stop stopColor='#d5ac40' />
          <stop offset='.25' stopColor='#fff0b6' />
          <stop offset='.6' stopColor='#f1ce60' />
          <stop offset='1' stopColor='#d1a643' />
        </linearGradient>
        <pattern
          id={`${id}-marks`}
          width='36'
          height='20'
          patternUnits='userSpaceOnUse'
        >
          <path d='M0 0l36 20m0-20L0 20' stroke='currentColor' opacity='.065' />
          <circle cx='18' cy='10' r='1.2' fill='currentColor' opacity='.14' />
        </pattern>
        <radialGradient id={`${id}-fade`}>
          <stop offset='.48' stopColor='white' />
          <stop offset='1' stopColor='white' stopOpacity='0' />
        </radialGradient>
        <mask id={`${id}-mask`}>
          <rect width='620' height='540' fill={`url(#${id}-fade)`} />
        </mask>
        <path
          id={`${id}-plate`}
          d='M145 320Q132 312 145 304L296 221Q310 214 324 221L475 304Q488 312 475 320L324 405Q310 412 296 405Z'
        />
        <path
          id={`${id}-node`}
          d='M-52 6Q-62 0 -52 -6L-10 -29Q0 -34 10 -29L52 -6Q62 0 52 6L10 29Q0 34 -10 29Z'
        />
      </defs>
      <rect
        width='620'
        height='540'
        fill={`url(#${id}-marks)`}
        mask={`url(#${id}-mask)`}
      />
      <g stroke='currentColor' opacity='.26' strokeWidth='1.25'>
        <path
          strokeDasharray='5 6'
          d='M93 144L310 24L527 144M93 371L310 491L527 371M93 144v227m434-227v227'
        />
        <path d='M310 11v26m-12-13h24M310 478v26m-12-13h24M22 260h22m-11-11v22m544-11h22m-11-11v22' />
      </g>
      {connections.map(({ x, y, d, icon: Icon }, index) => (
        <g key={d}>
          <path
            d={d}
            stroke='currentColor'
            strokeOpacity='.64'
            strokeWidth='1.6'
            strokeLinejoin='round'
          />
          <path
            className='gateway-packet'
            d={d}
            pathLength='100'
            stroke='#c89020'
            strokeDasharray='8 92'
            strokeWidth='4'
            strokeLinecap='round'
            style={{ animationDelay: `-${index * 0.5}s` }}
          />
          <g transform={`translate(${x} ${y})`}>
            <use href={`#${id}-node`} y='19' fill='#102719' opacity='.08' />
            <use
              href={`#${id}-node`}
              y='12'
              fill='#c4d2c6'
              stroke='#294534'
              strokeWidth='1.5'
            />
            <path d='M-57 0v12m114 0V0' stroke='#294534' strokeWidth='1.5' />
            <use
              href={`#${id}-node`}
              fill='#fffffe'
              stroke='#294534'
              strokeWidth='1.5'
            />
            <g transform='scale(1 .78) translate(-24 -24)' color='#152e24'>
              <Icon size={48} />
            </g>
          </g>
        </g>
      ))}
      <use href={`#${id}-plate`} y='51' fill='#142c21' opacity='.08' />
      <use
        href={`#${id}-plate`}
        y='30'
        fill='#143b2a'
        stroke='#142c21'
        strokeWidth='2'
      />
      <path
        d='M138 312v30l161 90 11 4 13-2 159-92v-30'
        fill='#174835'
        stroke='#142c21'
        strokeWidth='2'
      />
      <path d='M310 410v26l13-2 159-92v-30Z' fill='#102e22' />
      <path
        d='M150 333l147 82q13 7 26 0l146-82'
        stroke='#75a98d'
        strokeWidth='1.5'
      />
      {Array.from({ length: 8 }, (_, i) => (
        <path
          key={i}
          d={`M${170 + 9 * i} ${347 + i * 5}v8`}
          stroke='#eed790'
          strokeWidth='3'
          strokeLinecap='round'
        />
      ))}
      <g transform='translate(394 385) skewY(-29)' fill='#f9db42'>
        <circle r='3' />
        <circle cx='11' r='3' />
        <circle cx='22' r='3' />
      </g>
      <use
        href={`#${id}-plate`}
        fill='#f9fcf6'
        stroke='#142c21'
        strokeWidth='2'
      />
      <ellipse
        cx='310'
        cy='314'
        rx='134'
        ry='73'
        fill='#ebf1e1'
        stroke='#a3b498'
        strokeWidth='1.5'
      />
      <ellipse
        cx='310'
        cy='314'
        rx='116'
        ry='60'
        stroke='#557153'
        strokeDasharray='2 6'
        strokeWidth='2'
      />
      <g stroke='currentColor' strokeDasharray='4 5' opacity='.65'>
        <path d='M174 152v158m272-158v158M310 200v178' />
      </g>
      <g transform='translate(310 223)'>
        <g className='gateway-lower'>
          <LemonSlice paint={rind} />
        </g>
      </g>
      <g transform='translate(310 132)'>
        <g className='gateway-upper'>
          <LemonSlice paint={rind} />
          <g
            stroke='#143b2a'
            strokeWidth='2'
            strokeLinejoin='round'
            strokeLinecap='round'
          >
            <path
              d='M10-53C19-110 74-104 106-107C98-69 67-37 10-53Z'
              fill='#487755'
            />
            <path
              d='M106-107Q63-70 10-53C67-37 98-69 106-107Z'
              fill='#2f6249'
            />
            <path d='M4-49Q49-65 91-95M43-66l7-17m10 8 15 1' stroke='#d1e592' />
          </g>
        </g>
      </g>
    </svg>
  )
}
