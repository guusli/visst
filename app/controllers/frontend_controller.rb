# Serves the page of the new frontend (frontend/). It goes through Rails, not
# straight from public/, so it gets the sign-in redirect, the daily bank sync
# and the security headers of every other page.
class FrontendController < ApplicationController
  # `npm run build` in frontend/ writes it; the Docker image includes it.
  PAGE = Rails.public_path.join("next/app.html")

  def show
    return head :not_found unless PAGE.exist?

    render file: PAGE, layout: false
  end
end
