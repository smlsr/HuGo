import {
  ExtensionAboutPanel,
  type ExtensionAboutPanelProps,
} from '../components/version-about';

export function OptionsAboutMount(props: ExtensionAboutPanelProps) {
  return <ExtensionAboutPanel {...props} />;
}
