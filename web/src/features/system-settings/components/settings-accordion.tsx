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
import {
  AccordionItem,
  AccordionTrigger,
  AccordionContent,
} from '@/components/ui/accordion'
import { cn } from '@/lib/utils'

type SettingsAccordionProps = {
  value: string
  title: string
  summary?: React.ReactNode
  children: React.ReactNode
  className?: string
  keepMounted?: boolean
}

export function SettingsAccordion({
  value,
  title,
  summary,
  children,
  className,
  keepMounted,
}: SettingsAccordionProps) {
  return (
    <AccordionItem value={value} className={cn(className)}>
      <AccordionTrigger className='min-w-0 items-center gap-2 hover:no-underline'>
        <span className='flex min-w-0 flex-col gap-1 text-left'>
          <span className='text-base font-semibold break-all'>{title}</span>
          {summary}
        </span>
      </AccordionTrigger>
      <AccordionContent className='pt-4' keepMounted={keepMounted}>
        {children}
      </AccordionContent>
    </AccordionItem>
  )
}
