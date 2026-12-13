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
import { AlertCircle } from 'lucide-react'
import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { LoadingState } from '@/components/loading-state'
import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  exchangeCodexOAuthCode,
  startCodexOAuthLogin,
  type CodexOAuthCredential,
} from '../../api'
import type { PluginLoginInput } from '../../lib/plugin-login'
import { PasteStep, PluginCredentialDetails } from './plugin-login-steps'

const FORM_ID = 'codex-oauth-form'

type CodexOAuthDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The channel proxy; the code exchange goes through it. */
  proxy?: string
  onSuccess: (credential: CodexOAuthCredential) => void
}

type CodexOAuthState =
  | { status: 'starting' }
  | { status: 'ready'; flow: string; url: string }
  | { status: 'exchanging'; flow: string; url: string }
  | { status: 'failed'; error: unknown }
  | { status: 'done'; credential: CodexOAuthCredential }

export function CodexOAuthDialog(props: CodexOAuthDialogProps) {
  const { t } = useTranslation()
  const [state, setState] = useState<CodexOAuthState>({ status: 'starting' })
  const onSuccess = props.onSuccess
  const proxy = props.proxy
  // A mounted dialog opens one flow; Start again opens the next one.
  const generation = useRef(0)
  const started = useRef(false)

  const start = useCallback(async () => {
    generation.current += 1
    const current = generation.current
    setState({ status: 'starting' })
    try {
      const result = await startCodexOAuthLogin(proxy)
      if (current === generation.current) {
        setState({ status: 'ready', flow: result.flow, url: result.auth_url })
      }
    } catch (error) {
      if (current === generation.current) setState({ status: 'failed', error })
    }
  }, [proxy])

  useEffect(() => {
    if (started.current) return
    started.current = true
    void start()
  }, [start])

  const submit = useCallback(
    async (callbackUrl: string) => {
      if (state.status !== 'ready') return
      const { flow, url } = state
      const current = generation.current
      setState({ status: 'exchanging', flow, url })
      try {
        const credential = await exchangeCodexOAuthCode(flow, callbackUrl)
        if (current !== generation.current) return
        setState({ status: 'done', credential })
        onSuccess(credential)
      } catch (error) {
        // The server used the flow up before the exchange, so a failed
        // exchange can only be followed by a new sign-in.
        if (current === generation.current) {
          setState({ status: 'failed', error })
        }
      }
    },
    [state, onSuccess]
  )

  const handleSubmit = (input: PluginLoginInput) => {
    if ('callback_url' in input) void submit(input.callback_url)
  }

  let body: ReactNode = null
  if (state.status === 'ready' || state.status === 'exchanging') {
    body = (
      <PasteStep
        url={state.url}
        formId={FORM_ID}
        disabled={state.status === 'exchanging'}
        onSubmit={handleSubmit}
      />
    )
  } else if (state.status === 'done') {
    body = (
      <PluginCredentialDetails
        credential={{
          index: 0,
          label: state.credential.email,
          account_id: state.credential.account_id,
          expires_at: state.credential.expires_at,
        }}
      />
    )
  } else if (state.status === 'starting') {
    body = <LoadingState inline size='sm' message={t('Loading...')} />
  }

  const problem: ReactNode =
    state.status === 'failed' ? (
      <Alert variant='destructive'>
        <AlertCircle />
        <AlertTitle>{t('Login failed')}</AlertTitle>
        <AlertDescription>
          {getServerErrorMessage(state.error, t('Login failed'))}
        </AlertDescription>
        <AlertAction>
          <Button size='sm' variant='outline' onClick={() => void start()}>
            {t('Start again')}
          </Button>
        </AlertAction>
      </Alert>
    ) : null

  let footer: ReactNode = (
    <Button variant='outline' onClick={() => props.onOpenChange(false)}>
      {t('Cancel')}
    </Button>
  )
  if (state.status === 'done') {
    footer = (
      <Button onClick={() => props.onOpenChange(false)}>{t('Done')}</Button>
    )
  } else if (state.status === 'ready' || state.status === 'exchanging') {
    footer = (
      <>
        {footer}
        <Button
          type='submit'
          form={FORM_ID}
          disabled={state.status === 'exchanging'}
        >
          {state.status === 'exchanging' && (
            <Spinner data-icon='inline-start' />
          )}
          {t('Continue')}
        </Button>
      </>
    )
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Log in to {{name}}', { name: 'Codex' })}
      contentClassName='sm:max-w-lg'
      bodyClassName='flex flex-col gap-4'
      footer={footer}
    >
      {body}
      {problem}
    </Dialog>
  )
}
