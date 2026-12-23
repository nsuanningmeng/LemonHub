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
  Children,
  isValidElement,
  useState,
  type ReactElement,
  type ReactNode,
} from 'react'

import { useFixedContentLayout } from '@/hooks/use-fixed-content-layout'
import { cn } from '@/lib/utils'

import { Main } from './main'
import { PageFooterProvider } from './page-footer'

type SlotProps = { children?: ReactNode }

function SectionPageLayoutTitle(_props: SlotProps) {
  return null
}
SectionPageLayoutTitle.displayName = 'SectionPageLayout.Title'

function SectionPageLayoutDescription(_props: SlotProps) {
  return null
}
SectionPageLayoutDescription.displayName = 'SectionPageLayout.Description'

function SectionPageLayoutActions(_props: SlotProps) {
  return null
}
SectionPageLayoutActions.displayName = 'SectionPageLayout.Actions'

function SectionPageLayoutContent(_props: SlotProps) {
  return null
}
SectionPageLayoutContent.displayName = 'SectionPageLayout.Content'

function SectionPageLayoutBreadcrumb(_props: SlotProps) {
  return null
}
SectionPageLayoutBreadcrumb.displayName = 'SectionPageLayout.Breadcrumb'

export type SectionPageLayoutProps = {
  children: ReactNode
  fixedContent?: boolean
  eyebrow?: ReactNode
}

export function SectionPageLayout(props: SectionPageLayoutProps) {
  const fixedLayout = useFixedContentLayout()
  const [footerContainer, setFooterContainer] = useState<HTMLDivElement | null>(
    null
  )

  let title: ReactNode = null
  let description: ReactNode = null
  let actions: ReactNode = null
  let content: ReactNode = null
  let breadcrumb: ReactNode = null

  Children.forEach(props.children, (node) => {
    if (!isValidElement(node)) return
    const child = node as ReactElement<SlotProps>
    if (child.type === SectionPageLayoutTitle) title = child.props.children
    else if (child.type === SectionPageLayoutDescription) {
      description = child.props.children
    } else if (child.type === SectionPageLayoutActions) {
      actions = child.props.children
    } else if (child.type === SectionPageLayoutContent) {
      content = child.props.children
    } else if (child.type === SectionPageLayoutBreadcrumb) {
      breadcrumb = child.props.children
    }
  })

  return (
    <PageFooterProvider container={footerContainer}>
      <Main className={!fixedLayout ? 'overflow-y-auto' : undefined}>
        <div
          data-slot='carbon-workspace-header'
          className='bg-card/55 border-border/80 shrink-0 border-b px-3 py-3 @xl/content:px-5 @3xl/content:px-7 @3xl/content:py-3.5 [@media(max-height:30rem)]:py-1.5!'
        >
          {breadcrumb != null && (
            <div className='mb-1.5 sm:mb-2'>{breadcrumb}</div>
          )}
          {props.eyebrow != null && (
            <div className='carbon-kicker mb-1'>{props.eyebrow}</div>
          )}
          <div className='flex flex-wrap items-center justify-between gap-x-3 gap-y-2 sm:gap-x-4'>
            <div className='min-w-0 flex-1 basis-32'>
              <h1 className='text-lg font-bold tracking-tight wrap-anywhere @xl/content:text-xl'>
                {title}
              </h1>
              {description && (
                <p className='text-muted-foreground mt-0.5 max-w-2xl text-xs leading-relaxed sm:text-sm'>
                  {description}
                </p>
              )}
            </div>
            {actions != null && (
              <div className='flex max-w-full min-w-0 flex-wrap items-center gap-2 @xl/content:justify-end @3xl/content:gap-x-2.5'>
                {actions}
              </div>
            )}
          </div>
        </div>

        <div
          className={cn(
            'min-w-0 px-3 pt-3 pb-4 @xl/content:px-5 @3xl/content:px-7 @3xl/content:pt-4 @3xl/content:pb-6 [@media(max-height:30rem)]:pb-1!',
            fixedLayout ? 'min-h-0 flex-1' : 'shrink-0',
            fixedLayout &&
              (props.fixedContent ? 'overflow-hidden' : 'overflow-auto')
          )}
        >
          {content}
        </div>

        <div
          ref={setFooterContainer}
          className='bg-card/90 border-border/85 shrink-0 border-t px-3 py-2 empty:hidden @xl/content:px-5 @3xl/content:px-7 @3xl/content:py-2.5 [@media(max-height:30rem)]:py-1!'
        />
      </Main>
    </PageFooterProvider>
  )
}

SectionPageLayout.Title = SectionPageLayoutTitle
SectionPageLayout.Description = SectionPageLayoutDescription
SectionPageLayout.Actions = SectionPageLayoutActions
SectionPageLayout.Content = SectionPageLayoutContent
SectionPageLayout.Breadcrumb = SectionPageLayoutBreadcrumb
