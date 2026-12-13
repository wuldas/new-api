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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { isUpdateCheckRepo } from '@/features/system-update/releases'
import { SystemUpdateAction } from '@/features/system-update/system-update-action'
import { useStatus } from '@/hooks/use-status'
import { formatTimestamp } from '@/lib/format'

import { SettingsForm } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useUpdateOption } from '../hooks/use-update-option'

const createUpdateCheckerSchema = (t: (key: string) => string) =>
  z.object({
    UpdateCheckRepo: z
      .string()
      .refine(
        (value) => isUpdateCheckRepo(value.trim()),
        t('Enter a GitHub repository in owner/repo form')
      ),
  })

type UpdateCheckerFormValues = z.infer<
  ReturnType<typeof createUpdateCheckerSchema>
>

type UpdateCheckerSectionProps = {
  currentVersion?: string | null
  startTime?: number | null
  updateCheckRepo?: string
}

export function UpdateCheckerSection(props: UpdateCheckerSectionProps) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const updateOption = useUpdateOption()
  const formDefaults = useMemo<UpdateCheckerFormValues>(
    () => ({ UpdateCheckRepo: props.updateCheckRepo ?? '' }),
    [props.updateCheckRepo]
  )
  const form = useForm<UpdateCheckerFormValues>({
    resolver: zodResolver(createUpdateCheckerSchema(t)),
    defaultValues: formDefaults,
  })

  useResetForm(form, formDefaults)

  const uptime = props.startTime
    ? formatTimestamp(props.startTime)
    : t('Unknown')
  const version = status?.version || props.currentVersion || t('Unknown')

  const onSubmit = async (values: UpdateCheckerFormValues) => {
    const repo = values.UpdateCheckRepo.trim()
    if (repo === formDefaults.UpdateCheckRepo.trim()) return
    await updateOption.mutateAsync({ key: 'UpdateCheckRepo', value: repo })
  }

  return (
    <SettingsSection title={t('System maintenance')}>
      <div className='space-y-6'>
        <div className='grid gap-4 md:grid-cols-2'>
          <div className='rounded-lg border p-4'>
            <div className='text-muted-foreground text-sm'>
              {t('Current version')}
            </div>
            <div className='text-lg font-semibold break-all'>{version}</div>
          </div>
          <div className='rounded-lg border p-4'>
            <div className='text-muted-foreground text-sm'>
              {t('Uptime since')}
            </div>
            <div className='text-lg font-semibold'>{uptime}</div>
          </div>
        </div>
        <Form {...form}>
          <SettingsForm
            onSubmit={form.handleSubmit(onSubmit)}
            autoComplete='off'
          >
            <SettingsPageFormActions
              onSave={form.handleSubmit(onSubmit)}
              isSaving={updateOption.isPending}
              isSaveDisabled={!form.formState.isDirty}
            />
            <FormField
              control={form.control}
              name='UpdateCheckRepo'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Update check repository')}</FormLabel>
                  <FormControl>
                    <Input autoComplete='off' {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'The GitHub repository checked for new releases, in owner/repo form. Leave it empty to check the default repository.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </SettingsForm>
        </Form>
        <SystemUpdateAction compact={false} />
      </div>
    </SettingsSection>
  )
}
