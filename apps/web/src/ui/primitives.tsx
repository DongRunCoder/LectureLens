import * as Dialog from '@radix-ui/react-dialog';
import { clsx, type ClassValue } from 'clsx';
import { X } from 'lucide-react';
import type { ButtonHTMLAttributes, HTMLAttributes, ReactNode } from 'react';
import { twMerge } from 'tailwind-merge';

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger';
  size?: 'xs' | 'sm' | 'md';
}

export function Button({ variant = 'secondary', size = 'md', className, type = 'button', ...props }: ButtonProps) {
  return (
    <button
      type={type}
      className={cn(
        'inline-flex items-center justify-center gap-1.5 font-medium rounded-[9px] border transition-all duration-150 cursor-pointer select-none',
        'disabled:opacity-50 disabled:cursor-not-allowed active:not-disabled:scale-[0.985]',
        size === 'xs' && 'px-2 py-1 text-[11.5px] leading-tight',
        size === 'sm' && 'px-2.5 py-1.5 text-[12.5px] leading-tight',
        size === 'md' && 'px-3.5 py-2 text-[13px] leading-tight',
        variant === 'primary' &&
          'bg-[var(--ll-accent)] text-white border-transparent hover:bg-[var(--ll-accent-hover)] shadow-xs',
        variant === 'secondary' &&
          'bg-[var(--ll-surface)] text-[var(--ll-text)] border-[var(--ll-border-strong)] hover:bg-[var(--ll-surface-subtle)]',
        variant === 'ghost' &&
          'bg-transparent text-[var(--ll-text-secondary)] border-transparent hover:bg-[var(--ll-surface-subtle)] hover:text-[var(--ll-text)]',
        variant === 'danger' &&
          'bg-[var(--ll-danger-soft)] text-[var(--ll-danger)] border-transparent hover:opacity-90',
        className,
      )}
      {...props}
    />
  );
}

export function Badge({
  tone = 'neutral',
  className,
  title,
  children,
}: {
  tone?: 'neutral' | 'accent' | 'success' | 'warn' | 'danger';
  className?: string;
  title?: string;
  children: ReactNode;
}) {
  return (
    <span
      title={title}
      className={cn(
        'inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11.5px] font-medium leading-4 whitespace-nowrap',
        tone === 'neutral' && 'bg-[var(--ll-surface-subtle)] text-[var(--ll-text-secondary)] border border-[var(--ll-border)]',
        tone === 'accent' && 'bg-[var(--ll-accent-soft)] text-[var(--ll-accent)]',
        tone === 'success' && 'bg-[var(--ll-success-soft)] text-[var(--ll-success)]',
        tone === 'warn' && 'bg-[var(--ll-warn-soft)] text-[var(--ll-warn)]',
        tone === 'danger' && 'bg-[var(--ll-danger-soft)] text-[var(--ll-danger)]',
        className,
      )}
    >
      {children}
    </span>
  );
}

export function SurfaceCard({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <section
      className={cn(
        'rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-sm)] p-4',
        className,
      )}
      {...props}
    />
  );
}

export function EmptyState({
  icon,
  title,
  description,
  action,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center text-center py-10 px-6 rounded-2xl border border-dashed border-[var(--ll-border-strong)] bg-[var(--ll-surface-subtle)]/50">
      {icon ? <div className="mb-3 text-[var(--ll-muted)]">{icon}</div> : null}
      <p className="m-0 text-[14px] font-semibold text-[var(--ll-text)]">{title}</p>
      {description ? <p className="mt-1.5 mb-0 text-[12.5px] text-[var(--ll-muted)] max-w-md">{description}</p> : null}
      {action ? <div className="mt-4">{action}</div> : null}
    </div>
  );
}

export function Sheet({
  open,
  onOpenChange,
  title,
  description,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/30 backdrop-blur-[2px]" />
        <Dialog.Content
          aria-describedby={description ? undefined : undefined}
          className="fixed top-0 right-0 bottom-0 z-50 w-full max-w-[540px] bg-[var(--ll-surface)] border-l border-[var(--ll-border)] shadow-[var(--ll-shadow-lg)] flex flex-col focus:outline-none"
        >
          <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-[var(--ll-border)]">
            <div className="min-w-0">
              <Dialog.Title className="m-0 text-[15px] font-semibold text-[var(--ll-text)] truncate">{title}</Dialog.Title>
              {description ? (
                <Dialog.Description className="mt-0.5 mb-0 text-[12px] text-[var(--ll-muted)]">{description}</Dialog.Description>
              ) : null}
            </div>
            <Dialog.Close asChild>
              <button
                type="button"
                aria-label="关闭抽屉"
                className="p-1.5 rounded-lg text-[var(--ll-muted)] hover:bg-[var(--ll-surface-subtle)] hover:text-[var(--ll-text)] cursor-pointer border-0 bg-transparent"
              >
                <X className="w-4 h-4" />
              </button>
            </Dialog.Close>
          </div>
          <div className="flex-1 overflow-y-auto ll-scrollbar p-5">{children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export function Modal({
  open,
  onOpenChange,
  title,
  description,
  maxWidthClass = 'max-w-[560px]',
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  maxWidthClass?: string;
  children: ReactNode;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/35 backdrop-blur-[4px]" />
        <Dialog.Content
          className={cn(
            'fixed left-1/2 top-1/2 z-50 -translate-x-1/2 -translate-y-1/2 w-[calc(100vw-32px)]',
            maxWidthClass,
            'max-h-[85vh] flex flex-col rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-lg)] focus:outline-none overflow-hidden',
          )}
        >
          <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-[var(--ll-border)]">
            <div>
              <Dialog.Title className="m-0 text-[15.5px] font-semibold text-[var(--ll-text)]">{title}</Dialog.Title>
              {description ? (
                <Dialog.Description className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">{description}</Dialog.Description>
              ) : null}
            </div>
            <Dialog.Close asChild>
              <button
                type="button"
                aria-label="关闭弹窗"
                className="p-1.5 rounded-lg text-[var(--ll-muted)] hover:bg-[var(--ll-surface-subtle)] hover:text-[var(--ll-text)] cursor-pointer border-0 bg-transparent"
              >
                <X className="w-4 h-4" />
              </button>
            </Dialog.Close>
          </div>
          <div className="flex-1 overflow-y-auto ll-scrollbar p-5">{children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
