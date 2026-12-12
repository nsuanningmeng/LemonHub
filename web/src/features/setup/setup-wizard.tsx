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
import { useNavigate } from '@tanstack/react-router'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LanguageSwitcher } from '@/components/language-switcher'
import { LoadingState } from '@/components/loading-state'
import { ThemeSwitch } from '@/components/theme-switch'
import { Form } from '@/components/ui/form'
import { Skeleton } from '@/components/ui/skeleton'
import { useSystemConfig } from '@/hooks/use-system-config'
import {
  getPasswordLengthState,
  passwordErrorMessage,
} from '@/lib/password-policy'

import { buildSetupPayload, getSetupStatus, submitSetup } from './api'
import { AdminStep } from './components/admin-step'
import { CompleteStep } from './components/complete-step'
import { DatabaseStep } from './components/database-step'
import { SetupProgress } from './components/setup-progress'
import { StepNavigation } from './components/step-navigation'
import { UsageModeStep } from './components/usage-mode-step'
import { SETUP_STEPS } from './steps'
import type { SetupFormValues, SetupStatus } from './types'

const DEFAULT_FORM_VALUES: SetupFormValues = {
  username: '',
  password: '',
  confirmPassword: '',
  usageMode: 'external',
}

export function SetupWizard() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { systemName, logo, loading: systemConfigLoading } = useSystemConfig()

  const [currentStep, setCurrentStep] = useState(0)
  const [setupStatus, setSetupStatus] = useState<SetupStatus | undefined>()
  const stepHeading = useRef<HTMLHeadingElement>(null)
  const previousStep = useRef(currentStep)
  const step = SETUP_STEPS[currentStep]

  useEffect(() => {
    if (previousStep.current !== currentStep) {
      stepHeading.current?.focus()
      previousStep.current = currentStep
    }
  }, [currentStep])

  const form = useForm<SetupFormValues>({
    defaultValues: DEFAULT_FORM_VALUES,
    mode: 'onBlur',
  })

  const watchedValues = form.watch()

  const {
    data: statusResponse,
    isLoading,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['setup-status'],
    queryFn: getSetupStatus,
    retry: false,
  })

  const mutation = useMutation({
    mutationKey: ['setup-submit'],
    mutationFn: submitSetup,
    onSuccess: async (response) => {
      if (response.success) {
        toast.success(t('System initialized successfully! Redirecting…'))
        await queryClient.invalidateQueries({ queryKey: ['setup-status'] })
        setTimeout(() => {
          navigate({ to: '/' })
        }, 1200)
      } else {
        toast.error(
          response.message || t('Initialization failed, please try again.')
        )
      }
    },
    onError: () => {
      toast.error(t('Failed to initialize system'))
    },
  })

  useEffect(() => {
    if (!statusResponse) return

    if (!statusResponse.success) {
      toast.error(statusResponse.message || t('Failed to load setup status'))
      return
    }

    const status = statusResponse.data
    if (!status) return

    if (status.status) {
      navigate({ to: '/' })
      return
    }

    setSetupStatus(status)
    setCurrentStep(0)

    // Pre-fill usage mode if backend echoes it
    if (status.SelfUseModeEnabled) {
      form.setValue('usageMode', 'self', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
    } else if (status.DemoSiteEnabled) {
      form.setValue('usageMode', 'demo', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
    } else {
      form.setValue('usageMode', 'external', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [statusResponse, navigate, form])

  useEffect(() => {
    if (!setupStatus) return

    // Reset admin fields when backend reports they are already initialized
    if (setupStatus.root_init) {
      form.setValue('username', '', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
      form.setValue('password', '', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
      form.setValue('confirmPassword', '', {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
      })
    }
  }, [setupStatus, form])

  const currentStepComponent = useMemo(() => {
    if (currentStep === 0) {
      return <DatabaseStep status={setupStatus} />
    }
    if (currentStep === 1) {
      return (
        <AdminStep
          form={form}
          rootInitialized={Boolean(setupStatus?.root_init)}
        />
      )
    }
    if (currentStep === 2) {
      return <UsageModeStep form={form} />
    }
    return <CompleteStep status={setupStatus} values={watchedValues} />
  }, [currentStep, setupStatus, form, watchedValues])

  const validateAdminStep = () => {
    if (setupStatus?.root_init) return true

    const username = form.getValues('username')?.trim()
    const password = form.getValues('password')
    const confirmPassword = form.getValues('confirmPassword')

    if (!username) {
      form.setError('username', {
        type: 'manual',
        message: t('Please enter an administrator username'),
      })
      toast.error(t('Please enter an administrator username'))
      return false
    }

    const lengthState = getPasswordLengthState(password, true)
    if (lengthState !== 'valid') {
      form.setError('password', {
        type: 'manual',
        message: t(passwordErrorMessage(lengthState, true)),
      })
      return false
    }

    if (password !== confirmPassword) {
      form.setError('confirmPassword', {
        type: 'manual',
        message: t('Passwords do not match'),
      })
      return false
    }

    return true
  }

  const validateUsageModeStep = () => {
    const usageMode = form.getValues('usageMode')
    if (!usageMode) {
      form.setError('usageMode', {
        type: 'manual',
        message: t('Select a usage mode to continue'),
      })
      toast.error(t('Select a usage mode to continue'))
      return false
    }
    return true
  }

  const handleNextStep = () => {
    if (currentStep === 1 && !validateAdminStep()) return
    if (currentStep === 2 && !validateUsageModeStep()) return

    setCurrentStep((step) => Math.min(step + 1, SETUP_STEPS.length - 1))
  }

  const handlePreviousStep = () => {
    setCurrentStep((step) => Math.max(step - 1, 0))
  }

  const handleSubmit = async () => {
    const adminValid = validateAdminStep()
    const usageValid = validateUsageModeStep()
    if (!adminValid || !usageValid) return

    const payload = buildSetupPayload(
      form.getValues(),
      Boolean(setupStatus?.root_init)
    )

    mutation.mutate(payload)
  }

  const statusFailed =
    isError ||
    (!isLoading && (!statusResponse?.success || !statusResponse.data))

  let stepPanel = <LoadingState message={t('Loading setup status…')} />
  if (statusFailed) {
    stepPanel = (
      <ErrorState
        title={t('We could not load the setup status.')}
        onRetry={() => refetch()}
      />
    )
  } else if (setupStatus && !statusResponse?.data?.status) {
    stepPanel = (
      <>
        <div
          key={step.titleKey}
          className='motion-safe:animate-in motion-safe:fade-in-75 motion-safe:slide-in-from-bottom-1 motion-safe:duration-200 motion-safe:ease-out'
        >
          <h2
            id='setup-current-step'
            ref={stepHeading}
            tabIndex={-1}
            className='text-2xl font-semibold tracking-tight text-balance outline-none sm:text-3xl'
          >
            {t(step.titleKey)}
          </h2>
          <p className='text-muted-foreground mt-2 mb-7 text-sm leading-relaxed'>
            {t(step.descriptionKey)}
          </p>
          <Form {...form}>
            <form onSubmit={(event) => event.preventDefault()}>
              {currentStepComponent}
            </form>
          </Form>
        </div>

        <StepNavigation
          currentStep={currentStep}
          totalSteps={SETUP_STEPS.length}
          onBack={handlePreviousStep}
          onNext={handleNextStep}
          onSubmit={handleSubmit}
          isSubmitting={mutation.isPending}
        />
      </>
    )
  }

  return (
    <div className='mx-auto flex min-h-svh w-full max-w-5xl min-w-0 flex-col px-4 pb-8 [overflow-wrap:anywhere] sm:px-8 sm:pb-16'>
      <header className='flex min-h-20 items-center justify-between gap-3'>
        {systemConfigLoading ? (
          <Skeleton className='h-8 w-40 max-w-full' />
        ) : (
          <div className='flex min-w-0 items-center gap-2'>
            <img
              src={logo}
              alt={t('System logo')}
              className='size-9 shrink-0 object-contain'
            />
            <span
              className='min-w-0 truncate text-xl font-bold tracking-tight'
              title={systemName}
            >
              {systemName}
            </span>
          </div>
        )}
        <div className='flex shrink-0 items-center gap-1'>
          <LanguageSwitcher />
          <ThemeSwitch />
        </div>
      </header>

      <main className='bg-card my-auto grid min-w-0 grid-cols-1 rounded-2xl border md:min-h-[32rem] md:grid-cols-[35%_minmax(0,1fr)]'>
        <SetupProgress currentStep={currentStep} />
        <section
          aria-labelledby='setup-current-step'
          className='flex min-w-0 flex-col justify-between gap-8 p-5 sm:p-8 lg:p-12'
        >
          {stepPanel}
        </section>
      </main>
    </div>
  )
}
