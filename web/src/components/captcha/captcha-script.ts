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
interface CaptchaScript {
  id: string
  src: string
  isReady: () => boolean
}

// Share the download across widgets. The script owns failure cleanup so even
// a failed request that finishes after every widget unmounts can be retried.
export function loadCaptchaScript(
  sdk: CaptchaScript,
  onReady: () => void,
  onError: () => void
): () => void {
  if (sdk.isReady()) {
    onReady()
    return () => {}
  }

  const existing = document.querySelector<HTMLScriptElement>(`#${sdk.id}`)
  const script = existing ?? document.createElement('script')
  const finish = () => {
    unsubscribe()
    if (sdk.isReady()) onReady()
    else onError()
  }
  const unsubscribe = () => {
    script.removeEventListener('load', finish)
    script.removeEventListener('error', finish)
  }
  if (!existing) {
    script.id = sdk.id
    script.src = sdk.src
    script.async = true
    const discardInvalidScript = () => {
      if (!sdk.isReady()) script.remove()
    }
    script.addEventListener('error', discardInvalidScript, { once: true })
    script.addEventListener('load', discardInvalidScript, { once: true })
  }
  script.addEventListener('load', finish)
  script.addEventListener('error', finish)
  if (!existing) document.head.appendChild(script)
  return unsubscribe
}
