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
// AstrLink v1 caps a link at 32 KiB and credentials at 16 KiB.
const maxLinkSize = 32 * 1024
const invalidText = /[\p{Cc}\uFFFD]/u

export function buildAstrLinkImportUrl(provider: {
  origin: string
  name: string
  key: string
  models: readonly string[]
}): string | null {
  let site: URL
  try {
    site = new URL(provider.origin)
  } catch {
    return null
  }
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(site.hostname)
  if (
    site.origin !== provider.origin ||
    site.origin.length > 2048 ||
    (site.protocol !== 'https:' && !(site.protocol === 'http:' && local)) ||
    !provider.key.startsWith('sk-') ||
    !provider.key.slice(3).trim() ||
    invalidText.test(provider.key) ||
    new TextEncoder().encode(provider.key).length > 16_384
  ) {
    return null
  }

  const name =
    provider.name.replaceAll(/[\p{Cc}\uFFFD]+/gu, ' ').trim() || site.host
  const params = new URLSearchParams({
    kind: 'newapi',
    name: [...name].slice(0, 128).join(''),
    base_url: site.origin,
    api_key: provider.key,
  })
  // Serialized URLSearchParams and this prefix are ASCII, so length is bytes.
  const link = `astrlink://v1/providers/import?${params.toString()}`
  if (link.length > maxLinkSize) return null
  const models = new Set<string>()
  for (const id of provider.models) {
    if (
      !id ||
      id !== id.trim() ||
      id.includes(',') ||
      invalidText.test(id) ||
      [...id].length > 256
    ) {
      continue
    }
    models.add(id)
    if (models.size > 2000) return link
  }
  if (!models.size) return link
  params.set('models', [...models].join(','))
  const withModels = `astrlink://v1/providers/import?${params.toString()}`
  return withModels.length <= maxLinkSize ? withModels : link
}
