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
import { Database } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'

import type { SetupStatus } from '../types'

interface DatabaseStepProps {
  status?: SetupStatus
}

export function DatabaseStep(props: DatabaseStepProps) {
  const { t } = useTranslation()
  if (!props.status) return null
  const detected = props.status.database_type === 'postgres'

  return (
    <Alert variant={detected ? 'default' : 'destructive'}>
      <Database aria-hidden='true' />
      <AlertTitle>
        {detected ? t('PostgreSQL detected') : t('Database check')}
      </AlertTitle>
      <AlertDescription>
        {detected
          ? t(
              'Back up your PostgreSQL database and any separate log database regularly.'
            )
          : t(
              'PostgreSQL is required. Check SQL_DSN on the server and restart it.'
            )}
      </AlertDescription>
    </Alert>
  )
}
