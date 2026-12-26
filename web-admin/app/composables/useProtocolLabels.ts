import { useI18n } from "vue-i18n";
import { protocolError } from "~/utils/ai-protocols";

export function useProtocolLabels() {
  const { t, te, locale } = useI18n();
  const formatTime = (value: string) => {
    const date = new Date(value);
    return Number.isNaN(date.valueOf())
      ? "—"
      : date.toLocaleString(locale.value, {
          year: "numeric",
          month: "2-digit",
          day: "2-digit",
          hour: "2-digit",
          minute: "2-digit",
          second: "2-digit",
          hour12: false,
        });
  };
  const prefix = "settings.ai.protocols.";
  const tr = (key: string, args: Record<string, string | number> = {}) =>
    t(prefix + key, args);
  const errorText = (err: unknown) => {
    const { code, field } = protocolError(err);
    const key = "errors." + code;
    const existing = "settings.ai.connectionTest.errors." + code;
    const label = te(prefix + key)
      ? tr(key)
      : te(existing)
        ? t(existing)
        : tr("requestFailed");
    return [label, field, code].filter(Boolean).join(" · ");
  };
  const templateName = (id: string) =>
    (
      ({
        "openai.images.generations.json.v1": "Images Generations · JSON",
        "openai.images.edits.json.v1": "Images Edits · JSON",
        "openai.images.edits.multipart.v1": "Images Edits · Multipart",
        "openai.chat.completions.v1": "Chat Completions",
        "openai.responses.v1": "Responses",
        "openai.audio.speech.v1": "Audio Speech",
      }) as Record<string, string>
    )[id] ?? id;
  return { tr, errorText, templateName, formatTime };
}
