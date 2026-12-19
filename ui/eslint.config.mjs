import coreWebVitals from "eslint-config-next/core-web-vitals";
import typescript from "eslint-config-next/typescript";

const eslintConfig = [
  {
    ignores: [".next/**", "out/**", "next-env.d.ts", "src/lib/api/schema.d.ts"],
  },
  ...coreWebVitals,
  ...typescript,
  {
    // eslint-config-next 16 enables the React Compiler rules from eslint-plugin-react-hooks 7 as errors.
    // The app does not use the compiler; these stay off until the flagged code is reworked deliberately.
    rules: {
      "react-hooks/set-state-in-effect": "off",
      "react-hooks/refs": "off",
      "react-hooks/purity": "off",
      "react-hooks/preserve-manual-memoization": "off",
    },
  },
];

export default eslintConfig;
