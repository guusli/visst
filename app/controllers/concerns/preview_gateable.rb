module PreviewGateable
  extend ActiveSupport::Concern

  included do
    helper_method :preview_features_enabled?
  end

  def preview_features_enabled?
    Current.user&.preview_features_enabled? == true
  end

end
