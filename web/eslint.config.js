// ESLint flat config（整改 D-3）：vue/recommended 为基线，风格类规则按项目
// 现状宽松放行（渐进收紧原则——先保证正确性类问题，格式交由编辑器/后续统一）。
import pluginVue from 'eslint-plugin-vue'

export default [
  { ignores: ['dist/**', 'node_modules/**', 'ui-verify*.mjs'] },
  ...pluginVue.configs['flat/recommended'],
  {
    rules: {
      // ---- 项目现有风格差异（放宽，避免一次性大改面） ----
      'vue/max-attributes-per-line': 'off',
      'vue/singleline-html-element-content-newline': 'off',
      'vue/html-self-closing': 'off',
      'vue/html-indent': 'off',
      'vue/html-closing-bracket-newline': 'off',
      'vue/first-attribute-linebreak': 'off',
      'vue/attributes-order': 'off',
      'vue/multi-word-component-names': 'off', // App 等单词组件名
      'vue/require-default-prop': 'off',       // 大量可选 prop 靠 undefined 语义
      'vue/no-v-html': 'off',                  // Markdown 渲染处已做后端消毒
    },
  },
]
