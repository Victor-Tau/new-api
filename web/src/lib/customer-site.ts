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
// Only the registered first segment is sent to the same-origin API. Bootstrap
// must complete before any module reads site-scoped storage or auth state.
export async function customerSite(pathname: string) {
  const prefix = pathname.split('/')[1]
  if (!prefix || !/^(?:[a-z0-9-]|%[a-f0-9]{2})+$/i.test(prefix)) {
    throw new Error('Invalid site path')
  }
  const root = '/' + prefix + '/'
  const response = await fetch(root + 'api/site/bootstrap', {
    cache: 'no-store',
    credentials: 'omit',
    mode: 'same-origin',
    redirect: 'error',
  })
  if (!response.ok) throw new Error('Site unavailable')
  const config = await response.json()
  if (
    !config ||
    !Number.isSafeInteger(config.id) ||
    config.id < 1 ||
    config.root !== root ||
    !['retail', 'organization'].includes(config.kind)
  ) {
    throw new Error('Invalid site configuration')
  }
  return config
}
