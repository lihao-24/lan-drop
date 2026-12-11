import { createRoot } from 'react-dom/client'
import App from './App'
import './styles/app.css'

const viewport = window.visualViewport
if (viewport) {
  const update = () => {
    if (viewport.scale === 1) document.documentElement.style.setProperty('--viewport-height', viewport.height + 'px')
  }
  viewport.addEventListener('resize', update)
  update()
}

createRoot(document.getElementById('root')!).render(<App />)
