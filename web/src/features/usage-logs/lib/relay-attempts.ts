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
import type { RelayAttempt, RelayStages } from '../types'

export function numberedAttempts(stages?: RelayStages) {
  const attempts = stages?.attempts ?? []
  const count = Math.max(stages?.attempt_count ?? 0, attempts.length)
  return attempts.map((attempt, index) => ({
    attempt,
    number: count - attempts.length + index + 1,
    last: index === attempts.length - 1,
  }))
}

export function failedAttempt(attempt: RelayAttempt) {
  return (
    attempt.status != null &&
    attempt.status >= 400 &&
    !(
      attempt.status === 409 && attempt.upload?.fallback_reason === 'cache_miss'
    )
  )
}

export function measured(value?: number): value is number {
  return value != null && Number.isFinite(value) && value >= 0
}
