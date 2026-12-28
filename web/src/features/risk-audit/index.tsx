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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getAudit, getBlocks, updateAudit, type Change, type Rule } from './api'
import { History } from './components/history'
import { RuleEditor } from './components/rule-editor'
import { Rules } from './components/rules'

type Confirmation = Extract<Change, { kind: 'delete' | 'unblock' }>

export function RiskAudit() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const [editor, setEditor] = useState<Rule | 'new' | 'example'>()
  const [confirmation, setConfirmation] = useState<Confirmation>()
  const [order, setOrder] = useState<Extract<Change, { kind: 'order' }>>()
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 20 })
  const audit = useQuery({
    queryKey: ['risk-audit', 'overview'],
    queryFn: getAudit,
    meta: { errorToast: false },
    gcTime: 0,
  })
  const blocks = useQuery({
    queryKey: ['risk-audit', 'blocks', pagination],
    queryFn: () => getBlocks(pagination.pageIndex + 1, pagination.pageSize),
    meta: { errorToast: false },
    gcTime: 0,
  })
  const total = blocks.data?.total

  const refresh = () => client.invalidateQueries({ queryKey: ['risk-audit'] })
  const changes = useMutation({
    mutationFn: updateAudit,
    retry: false,
    onSuccess: async (_, change) => {
      setEditor(undefined)
      setConfirmation(undefined)
      const messages = {
        unblock: t('Session unblocked'),
        delete: t('Rule deleted'),
        save: t('Rule saved'),
        order: t('Rule order saved'),
      }
      toast.success(messages[change.kind])
      await refresh()
      if (change.kind === 'order') setOrder(undefined)
    },
  })
  const pending = changes.isPending
  const rules = audit.data?.rules ?? []
  const draft =
    order &&
    order.previous.length === rules.length &&
    order.previous.every((id, index) => rules[index].id === id)
      ? order
      : undefined
  const events = audit.data?.events ?? []
  const refreshing = audit.isFetching || blocks.isFetching

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Risk audit')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            aria-label={t('Refresh')}
            size='icon'
            variant='outline'
            onClick={() => {
              setOrder(undefined)
              void refresh()
            }}
            disabled={refreshing || pending}
          >
            <RefreshCw
              aria-hidden='true'
              className={refreshing ? 'motion-safe:animate-spin' : ''}
            />
          </Button>
          <Button
            disabled={
              !audit.isSuccess || pending || !!draft || rules.length >= 100
            }
            onClick={() => setEditor('new')}
          >
            <Plus aria-hidden='true' />
            {t('Add rule')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <Tabs defaultValue='rules' className='gap-4'>
            <div className='min-w-0 overflow-x-auto border-b'>
              <TabsList variant='line' aria-label={t('Risk audit')}>
                <TabsTrigger value='rules'>
                  {t('Rules')}
                  {audit.data && (
                    <Badge variant='secondary'>
                      {formatNumber(rules.length, locale)}
                    </Badge>
                  )}
                </TabsTrigger>
                <TabsTrigger value='events'>
                  {t('Recent events')}
                  {audit.data && (
                    <Badge variant='secondary'>
                      {formatNumber(events.length, locale)}
                    </Badge>
                  )}
                </TabsTrigger>
                <TabsTrigger value='blocks'>
                  {t('Active blocks')}
                  {total !== undefined && (
                    <Badge variant={total ? 'warning' : 'secondary'}>
                      {formatNumber(total, locale)}
                    </Badge>
                  )}
                </TabsTrigger>
              </TabsList>
            </div>
            <TabsContent value='rules' className='space-y-4'>
              {audit.isPending && <LoadingState />}
              {audit.isError && (
                <ErrorState
                  description={getServerErrorMessage(audit.error)}
                  onRetry={() => void audit.refetch()}
                />
              )}
              {audit.isSuccess && (
                <Rules
                  rules={rules}
                  order={draft}
                  onOrderChange={setOrder}
                  pending={pending}
                  onEdit={setEditor}
                  onDelete={(rule) => setConfirmation({ kind: 'delete', rule })}
                  submit={changes.mutate}
                />
              )}
            </TabsContent>
            <TabsContent value='events'>
              {audit.isPending && <LoadingState />}
              {audit.isError && (
                <ErrorState
                  description={getServerErrorMessage(audit.error)}
                  onRetry={() => void audit.refetch()}
                />
              )}
              {audit.isSuccess && <History rows={events} />}
            </TabsContent>
            <TabsContent value='blocks'>
              {blocks.isPending && <LoadingState />}
              {blocks.isError && (
                <ErrorState
                  description={getServerErrorMessage(blocks.error)}
                  onRetry={() => void blocks.refetch()}
                />
              )}
              {blocks.isSuccess && (
                <History
                  rows={blocks.data.items ?? []}
                  blocks={{
                    total: blocks.data.total,
                    pagination,
                    onPaginationChange: setPagination,
                    pending,
                    onUnblock: (block) =>
                      setConfirmation({ kind: 'unblock', block }),
                  }}
                />
              )}
            </TabsContent>
          </Tabs>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {editor && (
        <RuleEditor
          draft={editor}
          pending={pending}
          close={() => setEditor(undefined)}
          submit={changes.mutate}
        />
      )}
      {confirmation && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !pending) setConfirmation(undefined)
          }}
          title={
            confirmation.kind === 'delete'
              ? t('Delete this rule?')
              : t('Unblock this session?')
          }
          desc={
            confirmation.kind === 'delete' ? (
              t(
                'Delete the rule for {{code}}? Existing blocks will stay active.',
                { code: confirmation.rule.error_code }
              )
            ) : (
              <p className='break-all'>
                {t('Allow requests from session {{session}} again?', {
                  session: confirmation.block.inbound_session_id,
                })}
              </p>
            )
          }
          isLoading={pending}
          destructive={confirmation.kind === 'delete'}
          confirmText={
            confirmation.kind === 'delete' ? t('Delete') : t('Unblock')
          }
          handleConfirm={() => changes.mutate(confirmation)}
        />
      )}
    </>
  )
}
