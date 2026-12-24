import babel from '@babel/eslint-parser'
import hooks from 'eslint-plugin-react-hooks'

// Run from the repository root so the embedded browser scripts are in scope too.
export default [
  { ignores: ['web/src/chat/vendor/**'] },
  {
    files: ['web/**/*.ts', 'web/**/*.tsx', 'core/**/*.js'],
    rules: {
      'no-control-regex': 'error',
      'no-dupe-keys': 'error',
      'no-dupe-else-if': 'error',
      'no-duplicate-case': 'error',
      'no-unreachable': 'error',
      'no-unsafe-finally': 'error',
      'no-constant-binary-expression': 'error',
    },
  },
  {
    // TypeScript 7 handles types and unused names; Babel only parses syntax.
    files: ['web/**/*.ts', 'web/**/*.tsx'],
    languageOptions: {
      parser: babel,
      parserOptions: {
        requireConfigFile: false,
        babelOptions: {
          parserOpts: { plugins: ['typescript', 'jsx'] },
        },
      },
    },
    plugins: { 'react-hooks': hooks },
    rules: {
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'warn',
    },
  },
  {
    // This harness calls hooks directly against a mocked React runtime.
    files: ['web/src/chat/shared.test.ts'],
    rules: { 'react-hooks/rules-of-hooks': 'off' },
  },
  {
    files: ['core/**/*.js'],
    languageOptions: { sourceType: 'script' },
    rules: { 'no-unused-vars': 'warn' },
  },
  {
    files: ['core/internal/lite/preinstalled/*/web/*.js', 'core/internal/moeapi/client/region.js'],
    languageOptions: { sourceType: 'module' },
  },
]
