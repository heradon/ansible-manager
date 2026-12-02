import CodeMirror from "@uiw/react-codemirror";
import { yaml } from "@codemirror/lang-yaml";
import { oneDark } from "@codemirror/theme-one-dark";
import { useAuth } from "../auth";

export function CodeEditor({
  value,
  onChange,
  height = "420px",
  readOnly = false,
  placeholder
}: {
  value: string;
  onChange?: (value: string) => void;
  height?: string;
  readOnly?: boolean;
  placeholder?: string;
}) {
  const { theme } = useAuth();
  return (
    <div className="code-editor" style={{ height }}>
      <CodeMirror
        value={value}
        height={height}
        theme={theme === "dark" ? oneDark : "light"}
        extensions={[yaml()]}
        editable={!readOnly}
        readOnly={readOnly}
        placeholder={placeholder}
        onChange={(next) => onChange?.(next)}
        basicSetup={{
          lineNumbers: true,
          foldGutter: true,
          highlightActiveLine: !readOnly,
          highlightActiveLineGutter: !readOnly,
          autocompletion: true,
          bracketMatching: true,
          closeBrackets: !readOnly
        }}
      />
    </div>
  );
}
