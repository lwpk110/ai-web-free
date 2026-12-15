import "@openuidev/react-ui/defaults.css";
import "@openuidev/react-ui/index.css";
import { Renderer } from "@openuidev/react-lang";
import { ThemeProvider } from "@openuidev/react-ui/ThemeProvider";
import { aiWebFreeLibrary, aiWebFreeToolProvider } from "../../lib/openui-library";

export default function OpenUICard({ themeMode, code, running, onAction }: {
  themeMode: "light" | "dark";
  code: string;
  running: boolean;
  onAction: (event: unknown) => void;
}) {
  return (
    <ThemeProvider mode={themeMode}>
      <div className="openui-scope w-full overflow-x-auto">
        <Renderer
          library={aiWebFreeLibrary}
          response={code}
          isStreaming={running}
          toolProvider={aiWebFreeToolProvider}
          onAction={onAction}
        />
      </div>
    </ThemeProvider>
  );
}
