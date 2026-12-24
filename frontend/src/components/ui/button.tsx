import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

const styles = cva('button inline-flex shrink-0 items-center justify-center gap-2 whitespace-nowrap rounded-md font-medium transition-colors disabled:pointer-events-none disabled:opacity-50 [&_svg]:shrink-0', {
  variants: {
    variant: {
      default: 'bg-primary text-primary-foreground shadow-xs hover:bg-primary-hover',
      outline: 'border border-border bg-background text-foreground shadow-xs hover:bg-hover',
      ghost: 'text-secondary hover:text-foreground hover:bg-hover',
      danger: 'bg-danger text-primary-foreground hover:brightness-95',
    },
    size: { default: 'h-9 px-4', sm: 'h-8 px-3', icon: 'size-8', xs: 'size-7' },
  },
  defaultVariants: { variant: 'default', size: 'default' },
})

type ButtonProps = ComponentProps<'button'> & VariantProps<typeof styles>

export function Button({ className, variant, size, type = 'button', ...props }: ButtonProps) {
  return <button type={type} className={cn(styles({ variant, size }), className)} {...props} />
}

export function IconButton({ label, ...props }: ButtonProps & { label: string }) {
  return <Button size="icon" variant="ghost" aria-label={label} title={label} {...props} />
}
