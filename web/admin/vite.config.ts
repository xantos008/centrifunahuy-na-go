import { defineConfig } from "vite";

const notices = "third-party-licenses.txt";

export default defineConfig({
  base: "./",
  plugins: [
    {
      name: "format-license-notices",
      apply: "build",
      generateBundle: {
        order: "post",
        handler(_options, bundle) {
          const notice = bundle[notices];
          if (notice?.type === "asset" && typeof notice.source === "string") {
            notice.source = notice.source.replace(/[\t ]+$/gm, "");
          }
        },
      },
    },
  ],
  build: {
    license: { fileName: notices },
    rolldownOptions: {
      output: {
        postBanner: `/* See ${notices} for applicable dependency licenses. */`,
      },
    },
  },
});
