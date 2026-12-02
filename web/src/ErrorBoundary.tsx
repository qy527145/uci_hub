import { Component, type ErrorInfo, type ReactNode } from 'react'

interface Props {
  children: ReactNode
}
interface State {
  error: Error | null
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('[uci_hub] render error', error, info.componentStack)
  }

  render() {
    const { error } = this.state
    if (!error) return this.props.children
    return (
      <div
        style={{
          position: 'fixed',
          inset: 0,
          display: 'grid',
          placeItems: 'center',
          background: 'var(--ink-0)',
          zIndex: 999,
        }}
      >
        <div
          style={{
            maxWidth: 540,
            padding: '28px 32px',
            background: 'var(--ink-1)',
            border: '1px solid var(--clay)',
            borderRadius: 'var(--r-lg)',
            boxShadow: '0 24px 64px rgba(0,0,0,.5)',
          }}
        >
          <h2
            style={{
              fontFamily: 'var(--serif)',
              fontSize: '1.1rem',
              color: 'var(--clay)',
              marginBottom: 10,
            }}
          >
            界面渲染出错
          </h2>
          <pre
            style={{
              fontFamily: 'var(--mono)',
              fontSize: '0.74rem',
              color: 'var(--ivory-dim)',
              background: 'var(--ink-0)',
              border: '1px solid var(--line)',
              borderRadius: 'var(--r-md)',
              padding: '10px 12px',
              overflowX: 'auto',
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-all',
              marginBottom: 16,
            }}
          >
            {error.message}
          </pre>
          <button
            onClick={() => this.setState({ error: null })}
            style={{
              padding: '7px 16px',
              borderRadius: 'var(--r-md)',
              border: '1px solid var(--clay)',
              background: 'transparent',
              color: 'var(--clay)',
              fontSize: '0.8rem',
              cursor: 'pointer',
            }}
          >
            重试
          </button>
        </div>
      </div>
    )
  }
}
