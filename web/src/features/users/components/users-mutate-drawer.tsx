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
import { useQuery } from '@tanstack/react-query'
import { Pencil } from 'lucide-react'
import { useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { PasswordInput } from '@/components/password-input'
import { PasswordStrength } from '@/components/password-strength'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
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
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  EMPTY_PERMISSION_CATALOG,
  hasPermission,
  normalizeAdminPermissions,
} from '@/lib/admin-permissions'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { formatQuota, parseQuotaFromDollars } from '@/lib/format'
import {
  getPasswordLengthState,
  passwordErrorMessage,
} from '@/lib/password-policy'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  createUser,
  updateUser,
  getUser,
  getAssignableUserGroups,
  getPermissionCatalog,
  setUserRequestBodyRecord,
} from '../api'
import { BINDING_FIELDS, ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  userFormSchema,
  type UserFormValues,
  USER_FORM_DEFAULT_VALUES,
  transformFormDataToPayload,
  transformUserToFormDefaults,
} from '../lib'
import type { User } from '../types'
import { UserQuotaDialog } from './user-quota-dialog'
import { useUsers } from './users-provider'

type UsersMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: User
}

// Reads record_request_body out of the raw per-user setting JSON string.
function parseRecordRequestBody(setting?: string): boolean {
  if (!setting) return false
  try {
    const parsed = JSON.parse(setting) as { record_request_body?: boolean }
    return !!parsed.record_request_body
  } catch {
    return false
  }
}

export function UsersMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: UsersMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!currentRow
  // Per-user money policy (referral commission rate + cash-settled flag) is root-only; the
  // backend rejects non-root admins, so hide these controls for them (existing values are
  // preserved server-side when not submitted).
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const { triggerRefresh } = useUsers()
  const currentUser = useAuthStore((s) => s.auth.user)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [quotaDialogOpen, setQuotaDialogOpen] = useState(false)
  // Per-user full-request-body recording (admin-only, default off). Persisted
  // via its own audited endpoint independent of the main form save.
  const [recordRequestBody, setRecordRequestBody] = useState(false)
  const [recordRequestBodyBusy, setRecordRequestBodyBusy] = useState(false)

  // Fetch groups
  const { data: groupsData } = useQuery({
    queryKey: ['groups', 'users'],
    queryFn: getAssignableUserGroups,
    staleTime: 5 * 60 * 1000,
  })

  const groups = groupsData?.data || []

  // Permission catalog is owned by the backend; fetched once and reused.
  const { data: permissionCatalog = EMPTY_PERMISSION_CATALOG } = useQuery({
    queryKey: ['admin-permission-catalog'],
    queryFn: getPermissionCatalog,
    staleTime: 5 * 60 * 1000,
  })

  const form = useForm<UserFormValues>({
    resolver: zodResolver(userFormSchema),
    defaultValues: USER_FORM_DEFAULT_VALUES,
  })

  // A reopened editor owns a new cycle, even when its user ID is unchanged.
  const [retry, setRetry] = useState(0)
  const editorCycle = useMemo(
    () => ({ open, userId: currentRow?.id, active: false, retry }),
    [open, currentRow?.id, retry]
  )
  useLayoutEffect(() => {
    editorCycle.active = editorCycle.open
    return () => {
      editorCycle.active = false
    }
  }, [editorCycle])

  // The list row doesn't carry all permissions and settlement settings.
  // Require the detail response from this opening before writing the user.
  const [detail, setDetail] = useState<{
    cycle: typeof editorCycle
    success: boolean
  } | null>(null)
  const currentDetail = detail?.cycle === editorCycle ? detail : null
  const waitingForDetail = isUpdate && !currentDetail?.success

  // Load existing data when updating
  useEffect(() => {
    let active = true
    setRecordRequestBodyBusy(false)
    setQuotaDialogOpen(false)
    setDetail(null)
    if (editorCycle.open && editorCycle.userId !== undefined && currentRow) {
      form.reset(transformUserToFormDefaults(currentRow))
      setRecordRequestBody(parseRecordRequestBody(currentRow.setting))
      // Do not reuse a pending read owned by an earlier opening of this user.
      getUser(editorCycle.userId, { disableDuplicate: true })
        .then((result) => {
          if (!active || !editorCycle.active) return
          if (
            result.success &&
            result.data &&
            result.data.id === editorCycle.userId
          ) {
            form.reset(transformUserToFormDefaults(result.data), {
              keepDirtyValues: true,
            })
            setRecordRequestBody(parseRecordRequestBody(result.data.setting))
            setDetail({ cycle: editorCycle, success: true })
          } else {
            setDetail({ cycle: editorCycle, success: false })
          }
        })
        .catch(() => {
          if (active && editorCycle.active) {
            setDetail({ cycle: editorCycle, success: false })
          }
        })
    } else if (editorCycle.open) {
      // For create, reset to defaults
      form.reset(USER_FORM_DEFAULT_VALUES)
      setRecordRequestBody(false)
    }
    return () => {
      active = false
    }
  }, [editorCycle, form, currentRow])

  const handleRecordRequestBodyChange = async (next: boolean) => {
    if (!currentRow || waitingForDetail) return
    setRecordRequestBodyBusy(true)
    // Optimistic; revert on failure.
    setRecordRequestBody(next)
    try {
      const result = await setUserRequestBodyRecord(currentRow.id, next)
      if (!editorCycle.active) return
      if (result.success) {
        toast.success(
          next
            ? t('Request body recording enabled')
            : t('Request body recording disabled')
        )
      } else {
        setRecordRequestBody(!next)
        toast.error(result.message || t(ERROR_MESSAGES.UPDATE_FAILED))
      }
    } catch {
      if (!editorCycle.active) return
      setRecordRequestBody(!next)
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      if (editorCycle.active) setRecordRequestBodyBusy(false)
    }
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'

  const { dirtyFields } = form.formState
  const currentQuotaRaw = form.watch('quota_dollars') || 0
  const selectedRole = form.watch('role')
  const canEditAdminPermissions = currentUser?.role === ROLE.SUPER_ADMIN
  const targetIsAdmin = (selectedRole ?? currentRow?.role ?? 0) >= ROLE.ADMIN

  const onSubmit = async (data: UserFormValues) => {
    if (waitingForDetail || !editorCycle.active) return
    if (!isUpdate || data.password) {
      const lengthState = getPasswordLengthState(data.password || '')
      if (lengthState !== 'valid') {
        form.setError('password', {
          type: 'manual',
          message: t(passwordErrorMessage(lengthState)),
        })
        return
      }
    }

    setIsSubmitting(true)
    try {
      const payload = transformFormDataToPayload(
        data,
        currentRow?.id,
        canEditAdminPermissions &&
          permissionCatalog.resources.length &&
          (!isUpdate || dirtyFields.admin_permissions)
          ? permissionCatalog
          : undefined
      )
      // Omission preserves concurrent updates. Explicit null clears a custom rate.
      if (!dirtyFields.group) delete payload.group
      if (!isRoot || !dirtyFields.aff_commission_percent) {
        delete payload.aff_commission_percent
      }
      if (!isRoot || !dirtyFields.aff_cash_settled) {
        delete payload.aff_cash_settled
      }
      const result = isUpdate
        ? await updateUser(payload as typeof payload & { id: number })
        : await createUser(payload)

      if (result.success) {
        toast.success(
          isUpdate
            ? t(SUCCESS_MESSAGES.USER_UPDATED)
            : t(SUCCESS_MESSAGES.USER_CREATED)
        )
        if (editorCycle.active) onOpenChange(false)
        triggerRefresh()
      } else {
        toast.error(
          result.message ||
            (isUpdate
              ? t(ERROR_MESSAGES.UPDATE_FAILED)
              : t(ERROR_MESSAGES.CREATE_FAILED))
        )
      }
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const refreshUserData = async () => {
    triggerRefresh()
    if (!editorCycle.active || editorCycle.userId === undefined) return
    try {
      const result = await getUser(editorCycle.userId, {
        disableDuplicate: true,
      })
      if (
        editorCycle.active &&
        result.success &&
        result.data &&
        result.data.id === editorCycle.userId
      ) {
        form.reset(transformUserToFormDefaults(result.data))
      }
    } catch {
      // Request errors are reported by the shared API interceptor.
    }
  }

  return (
    <>
      <Sheet
        open={open}
        onOpenChange={(v) => {
          onOpenChange(v)
          if (!v) {
            form.reset()
          }
        }}
      >
        <SheetContent
          className={sideDrawerContentClassName('sm:max-w-[600px]')}
        >
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle>
              {isUpdate ? t('Update') : t('Create')} {t('User')}
            </SheetTitle>
            <SheetDescription>
              {isUpdate
                ? t('Update the user by providing necessary info.')
                : t('Add a new user by providing necessary info.')}
            </SheetDescription>
          </SheetHeader>
          {currentDetail?.success === false && (
            <div
              role='alert'
              className='flex items-center justify-between gap-2 px-6'
            >
              {t('Failed to load users')}
              <Button
                type='button'
                variant='outline'
                onClick={() => setRetry((n) => n + 1)}
              >
                {t('Retry')}
              </Button>
            </div>
          )}
          <Form {...form}>
            <form
              id='user-form'
              autoComplete='off'
              onSubmit={form.handleSubmit(onSubmit)}
              className={sideDrawerFormClassName()}
            >
              {/* Basic Information */}
              <SideDrawerSection>
                <h3 className='text-sm font-medium'>
                  {t('Basic Information')}
                </h3>

                <FormField
                  control={form.control}
                  name='username'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Username')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          autoComplete='off'
                          placeholder={t('Enter username')}
                          disabled={isUpdate}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                {!isUpdate && (
                  <FormField
                    control={form.control}
                    name='role'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Role')}</FormLabel>
                        <Select
                          items={[
                            { value: '1', label: t('Common User') },
                            { value: '10', label: t('Admin') },
                          ]}
                          onValueChange={(value) =>
                            value !== null &&
                            field.onChange(Number.parseInt(value, 10))
                          }
                          value={String(field.value)}
                        >
                          <FormControl>
                            <SelectTrigger>
                              <SelectValue placeholder={t('Select a role')} />
                            </SelectTrigger>
                          </FormControl>
                          <SelectContent alignItemWithTrigger={false}>
                            <SelectGroup>
                              <SelectItem value='1'>
                                {t('Common User')}
                              </SelectItem>
                              <SelectItem value='10'>{t('Admin')}</SelectItem>
                            </SelectGroup>
                          </SelectContent>
                        </Select>
                        <FormDescription>
                          {t("Set the user's role (cannot be Root)")}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                )}

                <FormField
                  control={form.control}
                  name='display_name'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Display Name')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          autoComplete='off'
                          placeholder={t('Enter display name')}
                        />
                      </FormControl>
                      <FormDescription>
                        {t('Leave empty to use username')}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='password'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Password')}</FormLabel>
                      <FormControl
                        describedBy={
                          !isUpdate || field.value
                            ? 'user-password-strength'
                            : undefined
                        }
                      >
                        <PasswordInput
                          {...field}
                          value={field.value ?? ''}
                          autoComplete='new-password'
                          placeholder={
                            isUpdate
                              ? t('Leave empty to keep unchanged')
                              : t('Enter password (8-20 characters)')
                          }
                        />
                      </FormControl>
                      <PasswordStrength
                        id='user-password-strength'
                        quietWhenEmpty={isUpdate}
                        value={field.value ?? ''}
                      />
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </SideDrawerSection>

              {/* Group & Quota Settings (Update only) */}
              {isUpdate && (
                <SideDrawerSection>
                  <h3 className='text-sm font-medium'>{t('Group & Quota')}</h3>

                  <FormField
                    control={form.control}
                    name='group'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Group')}</FormLabel>
                        <Select
                          disabled={waitingForDetail}
                          items={groups.map((group) => ({
                            value: group,
                            label: group,
                          }))}
                          onValueChange={(value) =>
                            value !== null && field.onChange(value)
                          }
                          value={field.value}
                        >
                          <FormControl>
                            <SelectTrigger>
                              <SelectValue placeholder={t('Select a group')} />
                            </SelectTrigger>
                          </FormControl>
                          <SelectContent alignItemWithTrigger={false}>
                            <SelectGroup>
                              {groups.map((group) => (
                                <SelectItem key={group} value={group}>
                                  {group}
                                </SelectItem>
                              ))}
                            </SelectGroup>
                          </SelectContent>
                        </Select>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  <FormField
                    control={form.control}
                    name='quota_dollars'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Remaining Quota ({{currency}})', {
                            currency: currencyLabel,
                          })}
                        </FormLabel>
                        <div className='flex gap-2'>
                          <FormControl>
                            <Input
                              value={
                                tokensOnly
                                  ? String(field.value || 0)
                                  : (field.value || 0).toFixed(6)
                              }
                              readOnly
                              className='flex-1'
                            />
                          </FormControl>
                          <Button
                            type='button'
                            variant='outline'
                            disabled={waitingForDetail}
                            onClick={() => setQuotaDialogOpen(true)}
                          >
                            <Pencil className='mr-1 h-4 w-4' />
                            {t('Adjust Quota')}
                          </Button>
                        </div>
                        <FormDescription>
                          {formatQuota(parseQuotaFromDollars(field.value || 0))}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  <FormField
                    control={form.control}
                    name='remark'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Remark')}</FormLabel>
                        <FormControl>
                          <Textarea
                            {...field}
                            placeholder={t(
                              'Admin notes (only visible to admins)'
                            )}
                            rows={3}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  {isRoot && (
                    <>
                      <FormField
                        control={form.control}
                        name='aff_commission_percent'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>
                              {t('Referral Commission (%)')}
                            </FormLabel>
                            <FormControl>
                              <Input
                                type='number'
                                disabled={waitingForDetail}
                                min={0}
                                max={100}
                                value={field.value ?? ''}
                                onChange={(e) =>
                                  field.onChange(
                                    e.target.value === ''
                                      ? undefined
                                      : e.currentTarget.valueAsNumber
                                  )
                                }
                                name={field.name}
                                onBlur={field.onBlur}
                                ref={field.ref}
                                placeholder={t(
                                  'Leave empty to use the global rate'
                                )}
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Per-user referral commission rate for this inviter. Leave empty to inherit the global rate.'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />

                      <FormField
                        control={form.control}
                        name='aff_cash_settled'
                        render={({ field }) => (
                          <FormItem className={sideDrawerSwitchItemClassName()}>
                            <div className='flex flex-col gap-0.5'>
                              <FormLabel className='text-sm'>
                                {t('Cash-settled promoter')}
                              </FormLabel>
                              <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                                {t(
                                  'Suppresses the platform invitation bonus for this inviter; referral commission is recorded for off-platform cash settlement and not credited to their balance.'
                                )}
                              </FormDescription>
                            </div>
                            <FormControl>
                              <Switch
                                disabled={waitingForDetail}
                                checked={!!field.value}
                                onCheckedChange={field.onChange}
                              />
                            </FormControl>
                          </FormItem>
                        )}
                      />
                    </>
                  )}
                </SideDrawerSection>
              )}

              {/* Diagnostics (Update only) */}
              {isUpdate && (
                <SideDrawerSection>
                  <h3 className='text-sm font-medium'>{t('Diagnostics')}</h3>
                  <FormItem className={sideDrawerSwitchItemClassName()}>
                    <div className='flex flex-col gap-0.5'>
                      <FormLabel className='text-sm'>
                        {t('Record request body')}
                      </FormLabel>
                      <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                        {t(
                          'Store this user’s complete request bodies so admins can inspect them from the log details. Off by default; used for troubleshooting. Total storage is capped in System Settings → Operations → Performance.'
                        )}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        aria-label={t('Record request body')}
                        checked={recordRequestBody}
                        disabled={waitingForDetail || recordRequestBodyBusy}
                        onCheckedChange={handleRecordRequestBodyChange}
                      />
                    </FormControl>
                  </FormItem>
                </SideDrawerSection>
              )}

              {canEditAdminPermissions &&
                targetIsAdmin &&
                permissionCatalog.resources.length > 0 && (
                  <SideDrawerSection>
                    <h3 className='text-sm font-medium'>
                      {t('Admin Permissions')}
                    </h3>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Default administrator permissions can be overridden for this user.'
                      )}
                    </p>
                    <FormField
                      control={form.control}
                      name='admin_permissions'
                      render={({ field }) => {
                        const selected = normalizeAdminPermissions(
                          field.value,
                          permissionCatalog
                        )
                        return (
                          <FormItem>
                            <div className='space-y-3'>
                              {permissionCatalog.resources.map((resource) => (
                                <div
                                  key={resource.resource}
                                  className='space-y-2 rounded-md border p-3'
                                >
                                  <div className='text-sm font-medium'>
                                    {t(resource.label_key)}
                                  </div>
                                  <div className='space-y-2'>
                                    {resource.actions.map((option) => (
                                      <label
                                        key={option.action}
                                        className='flex items-start gap-3'
                                      >
                                        <Checkbox
                                          disabled={waitingForDetail}
                                          checked={
                                            selected[resource.resource]?.[
                                              option.action
                                            ] === true
                                          }
                                          onCheckedChange={(checked) => {
                                            field.onChange({
                                              ...selected,
                                              [resource.resource]: {
                                                ...selected[resource.resource],
                                                [option.action]:
                                                  checked === true,
                                              },
                                            })
                                          }}
                                        />
                                        <span className='flex flex-col gap-1'>
                                          <span className='text-sm font-medium'>
                                            {t(option.label_key)}
                                          </span>
                                          <span className='text-muted-foreground text-xs'>
                                            {t(option.description_key)}
                                          </span>
                                        </span>
                                      </label>
                                    ))}
                                  </div>
                                </div>
                              ))}
                            </div>
                            <FormMessage />
                          </FormItem>
                        )
                      }}
                    />
                    {currentUser && (
                      <p className='text-muted-foreground text-xs'>
                        {hasPermission(
                          currentUser,
                          ADMIN_PERMISSION_RESOURCES.CHANNEL,
                          ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
                        )
                          ? t(
                              'Your account can edit sensitive channel settings.'
                            )
                          : t(
                              'Your account cannot edit sensitive channel settings.'
                            )}
                      </p>
                    )}
                  </SideDrawerSection>
                )}

              {/* Binding Information (Read-only) */}
              {isUpdate && (
                <SideDrawerSection>
                  <h3 className='text-sm font-medium'>
                    {t('Binding Information')}
                  </h3>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Third-party account bindings (read-only, managed by user in profile settings)'
                    )}
                  </p>

                  <div className='flex flex-col gap-3'>
                    {BINDING_FIELDS.map(({ key, label }) => (
                      <div key={key}>
                        <Label className='text-muted-foreground text-xs'>
                          {t(label)}
                        </Label>
                        <Input
                          value={
                            (currentRow?.[key as keyof User] as string) || '-'
                          }
                          disabled
                          className='mt-1'
                        />
                      </div>
                    ))}
                  </div>
                </SideDrawerSection>
              )}
            </form>
          </Form>
          <SheetFooter className={sideDrawerFooterClassName()}>
            <SheetClose render={<Button variant='outline' />}>
              {t('Close')}
            </SheetClose>
            <Button
              form='user-form'
              type='submit'
              disabled={waitingForDetail || isSubmitting}
            >
              {isSubmitting ? t('Saving...') : t('Save changes')}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      {/* Adjust Quota Dialog */}
      {currentRow && (
        <UserQuotaDialog
          key={currentRow.id}
          open={quotaDialogOpen && !waitingForDetail}
          onOpenChange={setQuotaDialogOpen}
          userId={currentRow.id}
          currentQuota={parseQuotaFromDollars(currentQuotaRaw || 0)}
          onSuccess={refreshUserData}
        />
      )}
    </>
  )
}
