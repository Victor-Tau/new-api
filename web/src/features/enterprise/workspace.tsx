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
import { Link } from '@tanstack/react-router'
import { LogOut, ShieldCheck } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { SystemBrand } from '@/components/layout/components/system-brand'
import { AnimatedOutlet } from '@/components/page-transition'
import { SignOutDialog } from '@/components/sign-out-dialog'
import { SkipToMain } from '@/components/skip-to-main'
import { ThemeSwitch } from '@/components/theme-switch'
import { Button } from '@/components/ui/button'
import { SidebarProvider } from '@/components/ui/sidebar'
import { LayoutProvider } from '@/context/layout-provider'
import { SearchProvider } from '@/context/search-provider'
import { siteRoot } from '@/lib/site'

export function EnterpriseWorkspace({ children }: { children?: ReactNode }) {
  const { t } = useTranslation()
  const [signOut, setSignOut] = useState(false)
  return (
    <LayoutProvider>
      <SearchProvider>
        <SidebarProvider
          defaultOpen={false}
          className='h-svh flex-col overflow-hidden'
        >
          <SkipToMain />
          <header className='bg-background flex w-full items-center justify-between gap-2 border-b px-2 py-2 sm:px-5'>
            <nav
              aria-label={t('Overview')}
              className='flex min-w-0 items-center gap-2'
            >
              <div className='hidden max-w-48 shrink-0 truncate md:block'>
                <SystemBrand variant='inline' />
              </div>
              <Link
                to='/dashboard/$section'
                params={{ section: 'overview' }}
                className='hover:text-primary truncate rounded-md px-2 py-3 text-sm font-semibold md:py-1'
              >
                {decodeURIComponent(siteRoot.slice(1, -1))}
              </Link>
            </nav>
            <div className='flex shrink-0 items-center gap-1'>
              <Button
                variant='ghost'
                size='sm'
                className='min-h-11 min-w-11 sm:min-h-9'
                aria-label={t('Security & Access')}
                render={<Link to='/security' />}
              >
                <ShieldCheck />
                <span className='hidden sm:inline'>
                  {t('Security & Access')}
                </span>
              </Button>
              <LanguageSwitcher />
              <ThemeSwitch />
              <Button
                variant='ghost'
                size='icon'
                className='size-11 sm:size-9'
                aria-label={t('Sign out')}
                onClick={() => setSignOut(true)}
              >
                <LogOut />
              </Button>
            </div>
          </header>
          <main
            id='content'
            tabIndex={-1}
            className='@container/content flex min-h-0 flex-1 flex-col overflow-hidden'
          >
            {children ?? <AnimatedOutlet />}
          </main>
          <SignOutDialog open={signOut} onOpenChange={setSignOut} />
        </SidebarProvider>
      </SearchProvider>
    </LayoutProvider>
  )
}
