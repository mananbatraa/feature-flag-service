import js from "@eslint/js";
import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["dist/", "node_modules/"] },
  js.configs.recommended,
  ...tseslint.configs.strict,
  {
    rules: {
      // Index access is bounds-checked by the surrounding loops; with
      // noUncheckedIndexedAccess the assertion states that, not hides it.
      "@typescript-eslint/no-non-null-assertion": "off",
    },
  },
);
