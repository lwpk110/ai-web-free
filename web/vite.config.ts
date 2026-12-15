import { openuiPrompts } from "./scripts/openuiPrompts";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const apiTarget = process.env.VITE_API_TARGET || "http://localhost:18080";

export default defineConfig({
  plugins: [tailwindcss(), react(), openuiPrompts()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    chunkSizeWarningLimit: 3500,
    rollupOptions: {
      output: {
        manualChunks(id) {
          // 合并应用静态图标，保留 OpenUI 自带的动态图标按需加载。
          if (id.includes("/node_modules/lucide-react/") && !id.includes("/@openuidev/")) {
            return "icons";
          }
          if (
            id.includes("/node_modules/react/") ||
            id.includes("/node_modules/react-dom/") ||
            id.includes("/node_modules/scheduler/")
          ) {
            return "react-vendor";
          }
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/admin": apiTarget,
      "/v1": apiTarget,
      "/auth": apiTarget,
      "/backend-api": apiTarget,
      "/storage": apiTarget,
    },
  },
});
