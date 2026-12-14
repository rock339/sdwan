import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    environment: "jsdom",
    include: ["tests/**/*.test.js"],
    globals: false,
  },
  resolve: {
    alias: {
      // 组件使用 template 字符串，需要带编译器的构建。
      vue: "vue/dist/vue.esm-bundler.js",
    },
  },
});
