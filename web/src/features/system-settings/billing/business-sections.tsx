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
import { RatioSettingsCard } from '../models/ratio-settings-card'
import type { BillingSettings } from '../types'
import { createSectionRegistry } from '../utils/section-registry'
import { ReferralSettingsSection } from './referral-settings-section'
import { RetailPricingSection } from './retail-pricing-section'
import { TopUpDiscountSection } from './topup-discount-section'
import { VipManagementSection } from './vip-management-section'

const getModelDefaults = (settings: BillingSettings) => ({
  ModelPrice: settings.ModelPrice,
  ModelRatio: settings.ModelRatio,
  CacheRatio: settings.CacheRatio,
  CreateCacheRatio: settings.CreateCacheRatio,
  CompletionRatio: settings.CompletionRatio,
  ImageRatio: settings.ImageRatio,
  AudioRatio: settings.AudioRatio,
  AudioCompletionRatio: settings.AudioCompletionRatio,
  ExposeRatioEnabled: settings.ExposeRatioEnabled,
  BillingMode: settings['billing_setting.billing_mode'],
  BillingExpr: settings['billing_setting.billing_expr'],
  PluginBillingExpr: settings['billing_setting.plugin_billing_expr'],
})

const getGroupDefaults = (settings: BillingSettings) => ({
  TopupGroupRatio: settings.TopupGroupRatio,
  GroupRatio: settings.GroupRatio,
  UserUsableGroups: settings.UserUsableGroups,
  GroupGroupRatio: settings.GroupGroupRatio,
  AutoGroups: settings.AutoGroups,
  MaxTokenAutoGroups: settings.MaxTokenAutoGroups,
  DefaultUseAutoGroup: settings.DefaultUseAutoGroup,
  GroupSpecialUsableGroup:
    settings['group_ratio_setting.group_special_usable_group'],
})

const BUSINESS_SECTIONS = [
  {
    id: 'model-pricing',
    titleKey: 'Model Pricing',
    build: (settings: BillingSettings) => (
      <RatioSettingsCard
        titleKey='Model Pricing'
        modelDefaults={getModelDefaults(settings)}
        groupDefaults={getGroupDefaults(settings)}
        toolPricesDefault={settings['tool_price_setting.prices']}
        visibleTabs={['models', 'unset-models', 'tool-prices', 'upstream-sync']}
      />
    ),
  },
  {
    id: 'referral',
    titleKey: 'Invitation and rebate management',
    build: (settings: BillingSettings) => (
      <ReferralSettingsSection
        defaultRateBps={settings.ReferralDefaultRebateRate}
        exchangeRates={settings.ReferralRebateExchangeRates}
        inviterQuota={settings.QuotaForInviter}
        inviteeQuota={settings.QuotaForInvitee}
        invitationDelayHours={settings.InvitationRewardDelayHours}
        rebateDelayHours={settings.ReferralRebateDelayHours}
        complianceConfirmed={
          (settings['payment_setting.compliance_confirmed'] ?? false) &&
          settings['payment_setting.compliance_terms_version'] === 'v1'
        }
      />
    ),
  },
  {
    id: 'retail-pricing',
    titleKey: 'Retail pricing',
    build: (settings: BillingSettings) => (
      <RetailPricingSection
        key={settings.RetailPricing}
        raw={settings.RetailPricing}
      />
    ),
  },
  {
    id: 'discounts',
    titleKey: 'Discount groups',
    build: (settings: BillingSettings) => (
      <RetailPricingSection
        key={settings.RetailPricing}
        raw={settings.RetailPricing}
        emailRules={settings.EmailGroupRules}
        discounts
      />
    ),
  },
  {
    id: 'topup-discounts',
    titleKey: 'Top-up discounts',
    build: (settings: BillingSettings) => (
      <TopUpDiscountSection settings={settings} />
    ),
  },
  {
    id: 'vip',
    titleKey: 'VIP Management',
    build: (settings: BillingSettings) => (
      <VipManagementSection settings={settings} />
    ),
  },
] as const

type BusinessSectionId = (typeof BUSINESS_SECTIONS)[number]['id']

export const businessRegistry = createSectionRegistry<
  BusinessSectionId,
  BillingSettings
>({
  sections: BUSINESS_SECTIONS,
  defaultSection: 'model-pricing',
  basePath: '/billing',
  urlStyle: 'path',
})
