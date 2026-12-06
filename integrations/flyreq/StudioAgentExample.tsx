import { useState } from 'react';
import { useI18n } from '@/components/LanguageProvider';

const lake = '/studio-preview/image-examples/agent-lake.webp';

export function StudioAgentExample({ onSelect }: { onSelect: (files: FileList) => Promise<void> }) {
  const { locale } = useI18n();
  const en = locale === 'en';
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  async function selectImage() {
    setLoading(true);
    setError(false);
    try {
      const response = await fetch(lake);
      if (!response.ok) throw new Error();
      const files = new DataTransfer();
      files.items.add(new File([await response.blob()], 'agent-lake.webp', { type: 'image/webp' }));
      await onSelect(files.files);
    } catch {
      setError(true);
    } finally {
      setLoading(false);
    }
  }
  return <section className="studio-agent-example">
    <img className="studio-agent-avatar" src="/studio-preview/image-examples/agent-avatar.webp" alt="" />
    <div>
      <p>{en ? 'Try editing this example image.' : '试试用这张示例图片开始编辑。'}</p>
      <button type="button" disabled={loading} onClick={selectImage} aria-label={en ? 'Use example image' : '使用示例图片'}>
        <img src={lake} alt={en ? 'A lake below forested hills' : '群山与树林环绕的湖面'} />
      </button>
      {error && <small role="alert">{en ? 'Unable to load the image. Try again.' : '示例图片未能加载，请重试。'}</small>}
    </div>
  </section>;
}
