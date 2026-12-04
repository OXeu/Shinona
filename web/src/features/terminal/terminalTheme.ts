import type { ITheme } from '@xterm/xterm'

const light: ITheme = {
  background: '#ffffff', foreground: '#111115', cursor: '#111115', cursorAccent: '#ffffff',
  selectionBackground: '#e8eaef', selectionForeground: '#111115',
  black: '#30313a', red: '#b32438', green: '#146c3a', yellow: '#85520a',
  blue: '#1754a6', magenta: '#7a3893', cyan: '#006d7a', white: '#585a67',
  brightBlack: '#5d5e6b', brightRed: '#c12f44', brightGreen: '#197845', brightYellow: '#946015',
  brightBlue: '#225cb1', brightMagenta: '#853fa4', brightCyan: '#087684', brightWhite: '#111115',
}

const dark: ITheme = {
  background: '#09090b', foreground: '#f4f4f6', cursor: '#f4f4f6', cursorAccent: '#09090b',
  selectionBackground: '#23232c', selectionForeground: '#f4f4f6',
  black: '#666672', red: '#f87181', green: '#5ed178', yellow: '#f5b942',
  blue: '#7ba9f6', magenta: '#d6a4f4', cyan: '#6dcbd1', white: '#d3d3dd',
  brightBlack: '#8f90a0', brightRed: '#ff9aa5', brightGreen: '#8be6a0', brightYellow: '#ffcf75',
  brightBlue: '#a0c4ff', brightMagenta: '#eac2fd', brightCyan: '#9de4e8', brightWhite: '#f4f4f6',
}

export const terminalThemes = { light, dark } as const
