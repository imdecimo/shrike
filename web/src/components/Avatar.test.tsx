import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { Avatar } from './Avatar'

afterEach(cleanup)

describe('Avatar', () => {
  it('falls back to the first initial', () => {
    render(<Avatar username="alice" avatarUrl={null} />)
    expect(screen.getByText('A')).toBeInTheDocument()
  })
  it('renders the image when a URL is present', () => {
    render(<Avatar username="alice" avatarUrl="/uploads/avatars/a.png" />)
    const img = screen.getByRole('img', { name: 'alice 的头像' })
    expect(img).toHaveAttribute('src', '/uploads/avatars/a.png')
  })
})
