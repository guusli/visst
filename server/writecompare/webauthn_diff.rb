# Runs the credentials cmd/webauthndiff prints through the webauthn gem as
# Api::V1::PasskeysController does and reports where Go decided otherwise.

rp = WebAuthn::RelyingParty.new(name: "Sure", id: "localhost", allowed_origins: ["http://localhost:3000"], verify_attestation_statement: false)
rescued = [WebAuthn::Error, ActiveRecord::ActiveRecordError, ActionController::BadRequest, NoMethodError, TypeError]
bad = 0; stats = Hash.new(0)
STDIN.each_line do |line|
  row = JSON.parse(line)
  ruby = begin
    challenge = row["challenge"]
    if challenge.blank?
      ["failed"]
    else
      params = ActionController::Parameters.new(JSON.parse({ credential: row["credential"] }.to_json))
      payload = params.require(:credential)
      payload = payload.to_unsafe_h if payload.respond_to?(:to_unsafe_h)
      raise ActionController::BadRequest unless payload.is_a?(Hash)
      cred = rp.verify_registration(payload, challenge, user_presence: true, user_verification: true)
      ["verified", cred.id, cred.public_key, cred.sign_count]
    end
  rescue *rescued => e
    ["failed", e.class.name]
  rescue Exception => e
    ["raised", e.class.name]
  end
  go = row["outcome"]
  ok = case go
       when "verified" then ruby[0] == "verified" && ruby[1] == row["id"] && ruby[2] == row["public_key"] && ruby[3] == row["sign_count"]
       when "failed" then ruby[0] == "failed"
       else true
       end
  stats["#{go}/#{ruby[0]}"] += 1
  unless ok
    bad += 1
    puts "MISMATCH #{row['name']}: go=#{go} ruby=#{ruby.inspect}"
  end
  puts "UNSURE-but-#{ruby[0]} #{row['name']} #{ruby[1]}" if go == "unsure" && ruby[0] != "raised" && !row["name"].start_with?("flip")
end
p stats
puts "mismatches: #{bad}"
