import { Component, type ErrorInfo, type ReactNode } from 'react';

interface Props {
  label: string;
  children: ReactNode;
}

interface State {
  hasError: boolean;
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { hasError: false };

  static getDerivedStateFromError(): State {
    return { hasError: true };
  }

  componentDidCatch(_error: Error, _info: ErrorInfo) {
    // Intentionally suppress raw diagnostic payloads from UI surfaces.
  }

  render() {
    if (this.state.hasError) {
      return (
        <section role="alert" className="card error-boundary">
          <h2>{this.props.label} 暂时遇到渲染异常</h2>
          <p className="hint">后台本地服务与录音缓存未受影响，点击下方按钮即可局部恢复此视图。</p>
          <button type="button" className="btn secondary" onClick={() => this.setState({ hasError: false })}>
            重新加载该面板
          </button>
        </section>
      );
    }
    return this.props.children;
  }
}
